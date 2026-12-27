package metering

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strings"
)

const EventLimit = 1 << 20

// SSE retains exact event bytes. No bytes from an incomplete event are sent.
// The receiver is synchronous, providing bounded memory and backpressure.
func SSE(src io.Reader, receive func([]byte, []byte) error) error {
	r := bufio.NewReaderSize(src, 16<<10)
	var wire, data, partial bytes.Buffer
	for {
		line, e := r.ReadSlice('\n')
		if wire.Len()+len(line) > EventLimit {
			return fmt.Errorf("%w: SSE event size exceeds %d-byte limit", ErrUsage, EventLimit)
		}
		wire.Write(line)
		partial.Write(line)
		if e == bufio.ErrBufferFull {
			continue
		}
		if e != nil {
			if e == io.EOF && wire.Len() == 0 {
				return nil
			}
			if e == io.EOF {
				return fmt.Errorf("%w: SSE stream ended mid-event with %d trailing bytes", io.ErrUnexpectedEOF, wire.Len())
			}
			return e
		}
		line = append([]byte(nil), partial.Bytes()...)
		partial.Reset()
		// Parse complete lines only, preserving long lines assembled by ReadSlice.
		if len(line) > 0 && line[len(line)-1] == '\n' {
			if len(line) == 1 || bytes.Equal(line, []byte("\r\n")) {
				raw := append([]byte(nil), wire.Bytes()...)
				if e := receive(raw, bytes.TrimSuffix(data.Bytes(), []byte("\n"))); e != nil {
					return e
				}
				wire.Reset()
				data.Reset()
				continue
			}
			s := strings.TrimRight(string(line), "\r\n")
			if strings.HasPrefix(s, "data:") {
				s = strings.TrimPrefix(s, "data:")
				s = strings.TrimPrefix(s, " ")
				data.WriteString(s)
				data.WriteByte('\n')
			}
		}
	}
}
