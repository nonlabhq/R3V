package project

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// The reader an upload hands to storage can be rewound (a hosted team's
// storage then sends it as it reads it, instead of reading it all first):
// rewinding takes back what was counted, and a cancel stops its reads.
func TestUploadReaderRewinds(t *testing.T) {
	r := &Repo{}
	var last Progress
	r.OnProgress = func(p Progress) { last = p }
	tr := r.newTransfer(StageUploading, 1, 10)
	var rd io.Reader = tr.reader(bytes.NewReader([]byte("0123456789")), 10)
	rs, ok := rd.(io.ReadSeeker)
	if !ok {
		t.Fatal("the upload's reader can't be rewound")
	}
	buf := make([]byte, 4)
	rs.Read(buf)
	if last.Bytes != 4 {
		t.Fatalf("counted %d, want 4", last.Bytes)
	}
	if _, err := rs.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if last.Bytes != 0 {
		t.Errorf("after rewinding counted %d, want 0", last.Bytes)
	}
	if all, _ := io.ReadAll(rs); string(all) != "0123456789" || last.Bytes != 10 {
		t.Errorf("read %q, counted %d", all, last.Bytes)
	}
	r.Cancel = func() error { return ErrCancelled }
	rs.Seek(0, io.SeekStart)
	if _, err := rs.Read(buf); !errors.Is(err, ErrCancelled) {
		t.Errorf("read after a cancel: %v", err)
	}
}
