package record

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ErrEmptyLine is wrapped in a LineError when a blank line is met and the
// reader is configured to report it.
var ErrEmptyLine = errors.New("empty line")

// LineError locates a problem in an input file.
type LineError struct {
	File string
	Line int
	Err  error
}

func (e *LineError) Error() string {
	return fmt.Sprintf("%s:%d: %v", e.File, e.Line, e.Err)
}

func (e *LineError) Unwrap() error { return e.Err }

// Reader reads JSONL records one by one. After a *LineError the reader can be
// used again: the faulty line is skipped.
type Reader struct {
	name        string
	sc          *bufio.Scanner
	line        int
	ReportEmpty bool
}

// NewReader wraps r. name is used in error messages.
func NewReader(r io.Reader, name string) *Reader {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	return &Reader{name: name, sc: sc}
}

// Name returns the name given to the reader.
func (r *Reader) Name() string { return r.name }

// Line returns the number of the last line read.
func (r *Reader) Line() int { return r.line }

// Next returns the next record, io.EOF at the end, or a *LineError.
func (r *Reader) Next() (*Record, error) {
	for r.sc.Scan() {
		r.line++
		b := r.sc.Bytes()
		if r.line == 1 {
			b = trimBOM(b)
		}
		if len(strings.TrimSpace(string(b))) == 0 {
			if r.ReportEmpty {
				return nil, &LineError{File: r.name, Line: r.line, Err: ErrEmptyLine}
			}
			continue
		}
		rec, err := Parse(b)
		if err != nil {
			return nil, &LineError{File: r.name, Line: r.line, Err: fmt.Errorf("invalid JSON: %w", err)}
		}
		return rec, nil
	}
	if err := r.sc.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", r.name, err)
	}
	return nil, io.EOF
}

func trimBOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		return b[3:]
	}
	return b
}

// Writer writes records as JSONL.
type Writer struct {
	w     *bufio.Writer
	count int
}

// NewWriter wraps w.
func NewWriter(w io.Writer) *Writer {
	return &Writer{w: bufio.NewWriterSize(w, 256*1024)}
}

// Write encodes one record on its own line.
func (w *Writer) Write(r *Record) error {
	b, err := r.MarshalJSON()
	if err != nil {
		return err
	}
	if _, err := w.w.Write(b); err != nil {
		return err
	}
	w.count++
	return w.w.WriteByte('\n')
}

// Count returns the number of records written.
func (w *Writer) Count() int { return w.count }

// Flush flushes buffered data.
func (w *Writer) Flush() error { return w.w.Flush() }

// Input is an opened input: a file or stdin.
type Input struct {
	Name string
	io.ReadCloser
}

// Stdin is the conventional name for standard input.
const Stdin = "-"

// OpenInput opens a path, or stdin for "-".
func OpenInput(path string) (*Input, error) {
	if path == Stdin {
		return &Input{Name: "<stdin>", ReadCloser: io.NopCloser(os.Stdin)}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return &Input{Name: path, ReadCloser: f}, nil
}

// Output is a destination: a file or stdout.
type Output struct {
	io.Writer
	file *os.File
}

// CreateOutput creates path (and its parent directories), or uses stdout when
// path is empty or "-". It refuses to overwrite one of the inputs.
func CreateOutput(path string, inputs []string) (*Output, error) {
	if path == "" || path == "-" {
		return &Output{Writer: os.Stdout}, nil
	}
	if err := checkNotInput(path, inputs); err != nil {
		return nil, err
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	return &Output{Writer: f, file: f}, nil
}

// Close closes the underlying file, if any.
func (o *Output) Close() error {
	if o.file != nil {
		return o.file.Close()
	}
	return nil
}

func checkNotInput(out string, inputs []string) error {
	ao, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	so, errO := os.Stat(ao)
	for _, in := range inputs {
		if in == Stdin {
			continue
		}
		ai, err := filepath.Abs(in)
		if err != nil {
			return err
		}
		if ai == ao {
			return fmt.Errorf("output file %s is also an input", out)
		}
		if errO == nil {
			if si, err := os.Stat(ai); err == nil && os.SameFile(so, si) {
				return fmt.Errorf("output file %s is also an input", out)
			}
		}
	}
	return nil
}
