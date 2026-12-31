package workspaces

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"docode/internal/workspaces/fileops"

	"github.com/gorilla/websocket"
	core "k8s.io/api/core/v1"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/remotecommand"
)

var execCodec = func() kruntime.ParameterCodec {
	scheme := kruntime.NewScheme()
	if err := core.AddToScheme(scheme); err != nil {
		panic(err)
	}
	return kruntime.NewParameterCodec(scheme)
}()

func (r *Runtime) executor(pod *core.Pod, command []string, stdin, terminal bool) (remotecommand.Executor, error) {
	request := r.client.RESTClient().Post().Namespace(r.config.Namespace).Resource("pods").Name(pod.Name).SubResource("exec").
		VersionedParams(&core.PodExecOptions{
			Container: container, Command: command, Stdin: stdin, Stdout: true, Stderr: !terminal, TTY: terminal,
		}, execCodec)
	return remotecommand.NewSPDYExecutor(r.rest, http.MethodPost, request.URL())
}

func (r *Runtime) File(ctx context.Context, owner, id, action, path string, input io.Reader) (fileops.Result, error) {
	if !fileops.ValidPath(path) || (path == "." && action != "list") {
		return fileops.Result{Error: "Enter a path inside the workspace."}, nil
	}
	payload, err := r.fileJSON(ctx, owner, id, input, action, path)
	if err != nil {
		return fileops.Result{}, err
	}
	var result fileops.Result
	if err := json.Unmarshal(payload, &result); err != nil {
		return fileops.Result{}, fmt.Errorf("read workspace file response: %w", err)
	}
	return result, nil
}

func (r *Runtime) fileJSON(ctx context.Context, owner, id string, input io.Reader, args ...string) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	output := boundedBuffer{limit: 4 << 20}
	if err := r.streamFile(ctx, owner, id, input, &output, args...); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

const fileTransferTimeout = 5 * time.Minute

func (r *Runtime) streamFile(ctx context.Context, owner, id string, input io.Reader, output io.Writer, args ...string) error {
	check, cancel := context.WithTimeout(ctx, 8*time.Second)
	pod, err := r.readyPod(check, owner, id)
	cancel()
	if err != nil {
		return err
	}
	command := append([]string{"/usr/local/bin/dobox-files"}, args...)
	executor, err := r.executor(pod, command, input != nil, false)
	if err != nil {
		return err
	}
	if err := executor.StreamWithContext(ctx, remotecommand.StreamOptions{Stdin: input, Stdout: output, Stderr: io.Discard}); err != nil {
		return fmt.Errorf("workspace file command: %w", err)
	}
	return nil
}

func (r *Runtime) uploadFile(ctx context.Context, owner, id, name, replace string, length int64, input io.ReadCloser) (fileops.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, fileTransferTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = input.Close() })
	defer stop()
	output := boundedBuffer{limit: 4096}
	err := r.streamFile(ctx, owner, id, input, &output, "upload", name, replace, strconv.FormatInt(length, 10))
	if err != nil {
		return fileops.Result{}, err
	}
	var result fileops.Result
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		return result, fmt.Errorf("read workspace upload response: %w", err)
	}
	return result, nil
}

func (r *Runtime) downloadFile(ctx context.Context, owner, id, name string) (*bufio.Reader, func()) {
	ctx, cancel := context.WithTimeout(ctx, fileTransferTimeout)
	reader, writer := io.Pipe()
	input, keepOpen := io.Pipe()
	stop := context.AfterFunc(ctx, func() {
		_ = keepOpen.Close()
		_ = reader.CloseWithError(ctx.Err())
	})
	closeStream := func() {
		cancel()
		stop()
		_ = keepOpen.Close()
		_ = reader.Close()
	}
	go func() {
		defer input.Close()
		err := r.streamFile(ctx, owner, id, input, writer, "download", "--path", name)
		_ = writer.CloseWithError(err)
	}()
	return bufio.NewReaderSize(reader, 8192), closeStream
}

// boundedBuffer does not embed the buffer: io.Copy would use its ReadFrom
// method and skip the limit.
type boundedBuffer struct {
	buffer bytes.Buffer
	limit  int
}

func (b *boundedBuffer) Write(data []byte) (int, error) {
	if len(data) > b.limit-b.buffer.Len() {
		return 0, fmt.Errorf("workspace file response exceeded %d bytes", b.limit)
	}
	return b.buffer.Write(data)
}

func (b *boundedBuffer) Bytes() []byte { return b.buffer.Bytes() }

type terminalSizes struct {
	ctx   context.Context
	sizes chan remotecommand.TerminalSize
}

func (s terminalSizes) Next() *remotecommand.TerminalSize {
	select {
	case size := <-s.sizes:
		return &size
	case <-s.ctx.Done():
		return nil
	}
}

type terminalOutput struct{ conn *websocket.Conn }

func (o terminalOutput) Write(data []byte) (int, error) {
	_ = o.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := o.conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
		return 0, err
	}
	return len(data), nil
}

func readTerminal(ctx context.Context, conn *websocket.Conn, input *io.PipeWriter, sizes terminalSizes) {
	const pongTimeout = 60 * time.Second
	conn.SetReadLimit(64 * 1024)
	_ = conn.SetReadDeadline(time.Now().Add(pongTimeout))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(pongTimeout)) })
	for {
		var message struct {
			Input string `json:"input"`
			Cols  uint16 `json:"cols"`
			Rows  uint16 `json:"rows"`
		}
		if err := conn.ReadJSON(&message); err != nil {
			return
		}
		if message.Cols > 0 && message.Cols <= 500 && message.Rows > 0 && message.Rows <= 200 {
			select {
			case sizes.sizes <- remotecommand.TerminalSize{Width: message.Cols, Height: message.Rows}:
			case <-ctx.Done():
				return
			default:
			}
		}
		if message.Input != "" {
			if _, err := io.WriteString(input, message.Input); err != nil {
				return
			}
		}
	}
}

func serveTerminal(ctx context.Context, conn *websocket.Conn, executor remotecommand.Executor) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer conn.Close()
	input, keyboard := io.Pipe()
	defer input.Close()
	defer keyboard.Close()
	sizes := terminalSizes{ctx: ctx, sizes: make(chan remotecommand.TerminalSize, 8)}
	go func() {
		defer cancel()
		readTerminal(ctx, conn, keyboard, sizes)
	}()
	go func() {
		pings := time.NewTicker(25 * time.Second)
		defer pings.Stop()
		for {
			select {
			case <-pings.C:
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
					cancel()
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	if err := executor.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin: input, Stdout: terminalOutput{conn}, Tty: true, TerminalSizeQueue: sizes,
	}); err != nil && ctx.Err() == nil {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "Workspace terminal disconnected"), time.Now().Add(time.Second))
	}
}

func (r *Runtime) owned(ctx context.Context, owner, id string) error {
	_, err := r.claim(ctx, owner, id)
	return err
}

func (r *Runtime) taskExec(ctx context.Context, pod *core.Pod, args []string, input io.Reader, keepOpen bool) ([]byte, error) {
	executor, err := r.executor(pod, append([]string{"/usr/local/bin/dobox-files"}, args...), input != nil, false)
	if err != nil {
		return nil, err
	}
	return streamTask(ctx, executor, input, keepOpen)
}

// streamTask can keep stdin open after the request is sent, because the sandbox
// takes the end of stdin as the order to stop a running command.
func streamTask(ctx context.Context, executor remotecommand.Executor, input io.Reader, keepOpen bool) ([]byte, error) {
	streamCtx := ctx
	if keepOpen {
		reader, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()
		request := input
		go func() { _, _ = io.Copy(writer, request) }()
		input = reader
		var stop context.CancelFunc
		streamCtx, stop = context.WithCancel(context.WithoutCancel(ctx))
		defer stop()
		unregister := context.AfterFunc(ctx, func() {
			_ = writer.Close()
			timer := time.AfterFunc(2500*time.Millisecond, stop)
			<-streamCtx.Done()
			timer.Stop()
		})
		defer unregister()
	}
	output := boundedBuffer{limit: 32 << 20}
	if err := executor.StreamWithContext(streamCtx, remotecommand.StreamOptions{Stdin: input, Stdout: &output, Stderr: io.Discard}); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}
