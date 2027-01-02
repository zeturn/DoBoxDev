package fileops

import "bytes"

type Command struct {
	Command  []string `json:"command"`
	Cwd      string   `json:"cwd"`
	Timeout  int      `json:"timeout_sec"`
	Limit    int      `json:"output_limit"`
	Separate bool     `json:"separate_output,omitempty"`
}

type CommandResult struct {
	Output    string `json:"output"`
	Stderr    string `json:"stderr,omitempty"`
	ExitCode  int    `json:"exit_code"`
	Truncated bool   `json:"truncated"`
	TimedOut  bool   `json:"timed_out"`
}

type headTail struct {
	head, tail           []byte
	limit, count, cursor int
}

func (b *headTail) Write(p []byte) (int, error) {
	n := len(p)
	b.count += n
	if space := b.limit/2 - len(b.head); space > 0 {
		take := min(space, n)
		b.head = append(b.head, p[:take]...)
		p = p[take:]
	}
	size := b.limit - b.limit/2
	if len(p) >= size {
		b.tail = append(b.tail[:0], p[len(p)-size:]...)
		b.cursor = 0
		return n, nil
	}
	take := min(size-len(b.tail), len(p))
	b.tail = append(b.tail, p[:take]...)
	for _, value := range p[take:] {
		b.tail[b.cursor] = value
		b.cursor = (b.cursor + 1) % size
	}
	return n, nil
}

func (b *headTail) output() string {
	var out bytes.Buffer
	out.Write(b.head)
	out.Write(b.tail[b.cursor:])
	out.Write(b.tail[:b.cursor])
	return out.String()
}

// prefixBuffer keeps the first limit bytes. The buffer is not embedded because
// io.Copy would then use its ReadFrom method and skip the limit.
type prefixBuffer struct {
	buffer    bytes.Buffer
	limit     int
	truncated bool
}

func (b *prefixBuffer) Write(p []byte) (int, error) {
	n := len(p)
	take := min(n, b.limit-b.buffer.Len())
	b.truncated = b.truncated || take < n
	_, _ = b.buffer.Write(p[:take])
	return n, nil
}

func (b *prefixBuffer) String() string { return b.buffer.String() }
