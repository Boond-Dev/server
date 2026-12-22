package httpapi

import (
	"archive/zip"
	"bytes"
	"io"
	"testing"
	"time"

	"github.com/boond-dev/server/internal/domain"
)

func TestBackupStatusReuse(t *testing.T) {
	for _, tc := range []struct {
		status string
		age    time.Duration
		reuse  bool
	}{
		{"failed", 0, false}, {"ready", time.Minute, true}, {"queued", time.Minute, true}, {"queued", time.Hour, false}, {"ready", time.Hour, false},
	} {
		b := &domain.Backup{Status: tc.status, Created: domain.NewTime(time.Now().Add(-tc.age))}
		if reuseBackup(b) != tc.reuse {
			t.Errorf("unexpected reuse: %+v", tc)
		}
	}
}

func TestBackupRestorePreflight(t *testing.T) {
	manifest, err := buildBackupManifest(&domain.User{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	zip, err := backupZip(map[string][]byte{"backup.json": manifest})
	if err != nil {
		t.Fatal(err)
	}
	size := int64(len(zip))
	if err := checkRestore(zip, size, 0); err != nil {
		t.Fatal(err)
	}
	if checkRestore(zip, size-1, 0) == nil {
		t.Fatal("accepted oversized upload")
	}
	if checkRestore(zip, size, 1) == nil {
		t.Fatal("accepted missing record")
	}
	if checkRestore(zip[:len(zip)/2], size, 0) == nil {
		t.Fatal("accepted truncated ZIP")
	}
}

func TestBackupPreflightRejectsExpandedManifest(t *testing.T) {
	var buf bytes.Buffer
	archive := zip.NewWriter(&buf)
	member, err := archive.Create("backup.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(member, `{"schema":"boond.backup.v1","collections":[],"raindrops":[]}`); err != nil {
		t.Fatal(err)
	}
	padding := bytes.Repeat([]byte(" "), 1<<20)
	for range 64 {
		if _, err := member.Write(padding); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if buf.Len() > 1<<20 || checkRestore(buf.Bytes(), 1<<20, 0) == nil {
		t.Fatal("expanded manifest limit not enforced")
	}
}
