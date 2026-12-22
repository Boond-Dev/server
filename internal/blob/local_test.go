package blob

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalPutOpenDelete(t *testing.T) {
	l, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Put("covers/1/a.txt", bytes.NewReader([]byte("hello")), 10); err != nil {
		t.Fatal(err)
	}
	f, n, err := l.Open("covers/1/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if n != 5 {
		t.Fatalf("size=%d", n)
	}
	b, _ := io.ReadAll(f)
	if string(b) != "hello" {
		t.Fatalf("body=%q", b)
	}
	_ = f.Close()
	if err := l.Delete("covers/1/a.txt"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.Open("covers/1/a.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err=%v", err)
	}
}

func TestLocalBackupPermissions(t *testing.T) {
	l, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key := "backups/7/abc/backup.zip"
	if _, err := l.Put(key, bytes.NewBufferString("private"), 32); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"backups", "backups/7", "backups/7/abc", key} {
		info, err := os.Stat(filepath.Join(l.Root, part))
		if err != nil {
			t.Fatal(err)
		}
		if os.PathSeparator != '\\' && info.Mode().Perm()&0077 != 0 {
			t.Errorf("unexpected permissions on %s: %v", part, info.Mode())
		}
	}
}

func TestLocalRejectsTraversal(t *testing.T) {
	l, _ := NewLocal(t.TempDir())
	for _, key := range []string{"../x", "a/../../x", "/etc/passwd", ""} {
		if _, err := l.Put(key, bytes.NewReader(nil), 10); err == nil {
			t.Errorf("key %q accepted", key)
		}
	}
}

func TestLocalLimit(t *testing.T) {
	l, _ := NewLocal(t.TempDir())
	if _, err := l.Put("a", bytes.NewReader([]byte("hello")), 3); err == nil {
		t.Fatal("expected limit error")
	}
}
