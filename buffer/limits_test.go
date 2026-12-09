package buffer

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBufferReadFileSizeLimit(t *testing.T) {
	b := openBuffer(t, privateTemp(t), "", 0, 10)
	hash := mustRecord(t, b, testSnapshot(), testNow)
	name := "open/" + hash + ".yaml"
	path := filepath.Join(b.path, "open", hash+".yaml")

	// A file at the limit is still readable; one byte over must be rejected
	// before ReadFile allocates anything.
	if err := os.Truncate(path, maxRecordFileBytes); err != nil {
		t.Fatal(err)
	}
	data, present, err := b.read(name)
	if err != nil || !present || len(data) != maxRecordFileBytes {
		t.Fatalf("boundary read: len=%d present=%v err=%v", len(data), present, err)
	}
	if err := os.Truncate(path, maxRecordFileBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.read(name); err == nil {
		t.Fatal("oversized buffer file read")
	}
}

func TestBufferReadDirEntryLimit(t *testing.T) {
	root := privateTemp(t)
	for _, name := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	open := func() *os.File {
		dir, err := os.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { dir.Close() })
		return dir
	}
	if _, err := readDirLimited(open(), 2); err == nil {
		t.Fatal("oversized directory accepted")
	}
	entries, err := readDirLimited(open(), 3)
	if err != nil || len(entries) != 3 {
		t.Fatalf("exact directory boundary: %d %v", len(entries), err)
	}
}
