package workspaces

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pod, err := r.readyPod(ctx, owner, id)
	if err != nil {
		return fileops.Result{}, err
	}
	executor, err := r.executor(pod, []string{"/usr/local/bin/dobox-files", action, path}, input != nil, false)
	if err != nil {
		return fileops.Result{}, err
	}
	output := boundedBuffer{limit: 4 * 1024 * 1024}
	if err := executor.StreamWithContext(ctx, remotecommand.StreamOptions{Stdin: input, Stdout: &output, Stderr: io.Discard}); err != nil {
		return fileops.Result{}, fmt.Errorf("workspace file command: %w", err)
	}
	var result fileops.Result
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		return fileops.Result{}, fmt.Errorf("read workspace file response: %w", err)
	}
	return result, nil
}

type boundedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *boundedBuffer) Write(data []byte) (int, error) {
	if len(data) > b.limit-b.Len() {
		return 0, fmt.Errorf("workspace file response exceeded %d bytes", b.limit)
	}
	return b.Buffer.Write(data)
}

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
