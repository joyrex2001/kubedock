package reverseproxy

import (
	"bytes"
	"io"
	"strings"
	"syscall"
	"testing"
)

// brokenWriterTo and brokenReaderFrom stand in for the splice(2) shortcuts of
// a TCP connection on a kernel that fails them.
type brokenWriterTo struct{ io.Reader }

func (brokenWriterTo) WriteTo(io.Writer) (int64, error) { return 0, syscall.EIO }

type brokenReaderFrom struct{ io.Writer }

func (brokenReaderFrom) ReadFrom(io.Reader) (int64, error) { return 0, syscall.EIO }

func TestCopyDataSkipsShortcuts(t *testing.T) {
	const data = "Hello!\n"
	var out bytes.Buffer
	tests := []struct {
		name string
		dst  io.Writer
		src  io.Reader
	}{
		{"source with WriteTo", &out, brokenWriterTo{strings.NewReader(data)}},
		{"destination with ReadFrom", brokenReaderFrom{&out}, struct{ io.Reader }{strings.NewReader(data)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out.Reset()
			copyData(tt.dst, tt.src, tt.name)
			if out.String() != data {
				t.Errorf("expected %q to be copied, got %q", data, out.String())
			}
		})
	}
}
