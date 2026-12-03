package main

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestNoExtractSendsRawQueryOnEveryPut(t *testing.T) {
	f := newFake(t, "test-key")
	bin := f.addBin("")
	writeWorkDirFile(t, "a.zip", "PK fake zip bytes")
	writeWorkDirFile(t, "b.tar.gz", "not gzip at all")

	if _, _, err := runClient(t, nil, "bin", "upload", "--bin", bin, "--no-extract", "a.zip", "b.tar.gz"); err != nil {
		t.Fatalf("--no-extract run: %v", err)
	}
	if got := f.putQueries(); !reflect.DeepEqual(got, []string{"raw=1", "raw=1"}) {
		t.Errorf("PUT queries = %q, want raw=1 on both PUTs", got)
	}
	if got := f.stored(bin + "/a.zip"); got != "PK fake zip bytes" {
		t.Errorf("stored a.zip = %q, want the body unchanged", got)
	}

	f2 := newFake(t, "test-key")
	bin2 := f2.addBin("")
	writeWorkDirFile(t, "a.zip", "PK fake zip bytes")
	writeWorkDirFile(t, "b.tar.gz", "not gzip at all")
	if _, _, err := runClient(t, nil, "bin", "upload", "--bin", bin2, "a.zip", "b.tar.gz"); err != nil {
		t.Fatalf("plain run: %v", err)
	}
	if got := f2.putQueries(); !reflect.DeepEqual(got, []string{"", ""}) {
		t.Errorf("PUT queries = %q, want no query on a plain run", got)
	}
}

func TestArchiveExtractsIntoBinRootAndPath(t *testing.T) {
	f := newFake(t, "test-key")
	f.setUnpack(true)
	bin := f.addBin("")
	writeWorkDirFile(t, "dist/world.html", "<p>world</p>")
	writeWorkDirFile(t, "dist/sub/deep.html", "<p>deep</p>")

	stdout, stderr, err := runClient(t, nil, "bin", "upload", "--bin", bin, "--archive", "--color=no", "dist")
	if err != nil {
		t.Fatalf("--archive dist: %v; stderr %s", err, stderr)
	}
	base := os.Getenv("SANDBIN_URL")
	want := "extracted 2 files into " + base + "/" + bin + "/"
	if strings.TrimSpace(stdout) != want {
		t.Errorf("stdout = %q, want %q", strings.TrimSpace(stdout), want)
	}
	if got := f.stored(bin + "/world.html"); got != "<p>world</p>" {
		t.Errorf("stored world.html = %q", got)
	}
	if got := f.stored(bin + "/sub/deep.html"); got != "<p>deep</p>" {
		t.Errorf("stored sub/deep.html = %q", got)
	}

	// With --path, extracted files land under --path.
	stdout, stderr, err = runClient(t, nil, "bin", "upload", "--bin", bin, "--archive", "--path", "docs/v1", "--color=no", "dist")
	if err != nil {
		t.Fatalf("--archive --path: %v; stderr %s", err, stderr)
	}
	if !strings.Contains(stdout, base+"/"+bin+"/docs/v1/") {
		t.Errorf("stdout = %q, want destination %s/%s/docs/v1/", stdout, base, bin)
	}
	if got := f.stored(bin + "/docs/v1/world.html"); got != "<p>world</p>" {
		t.Errorf("stored docs/v1/world.html = %q", got)
	}
	if got := f.stored(bin + "/docs/v1/sub/deep.html"); got != "<p>deep</p>" {
		t.Errorf("stored docs/v1/sub/deep.html = %q", got)
	}
}

func TestArchiveExcludeGlobMatcher(t *testing.T) {
	f := newFake(t, "test-key")
	f.setUnpack(true)
	bin := f.addBin("")
	writeWorkDirFile(t, "site/index.html", "home")
	writeWorkDirFile(t, "site/top.log", "top log")
	writeWorkDirFile(t, "site/sub/nested.log", "nested log")
	writeWorkDirFile(t, "site/sub/keep.txt", "keep")
	writeWorkDirFile(t, "site/node_modules/pkg/a.js", "ignored")
	writeWorkDirFile(t, "site/a/b/c.tmp", "tmp")

	// * does not cross '/'; ** crosses '/'; directory name skips subtree.
	_, stderr, err := runClient(t, nil, "bin", "upload", "--bin", bin, "--archive",
		"--exclude", "*.log",
		"--exclude", "**/*.tmp",
		"--exclude", "node_modules",
		"site")
	if err != nil {
		t.Fatalf("--archive --exclude: %v; stderr %s", err, stderr)
	}

	if got := f.stored(bin + "/index.html"); got != "home" {
		t.Errorf("index.html = %q, want home", got)
	}
	if got := f.stored(bin + "/sub/keep.txt"); got != "keep" {
		t.Errorf("sub/keep.txt = %q, want keep", got)
	}
	if got := f.stored(bin + "/sub/nested.log"); got != "nested log" {
		t.Errorf("sub/nested.log = %q, want nested log (* must not match '/')", got)
	}
	for _, excluded := range []string{"top.log", "node_modules/pkg/a.js", "a/b/c.tmp"} {
		if got := f.stored(bin + "/" + excluded); got != "" {
			t.Errorf("%s = %q, want excluded", excluded, got)
		}
	}
}

func TestArchiveValidationErrors(t *testing.T) {
	f := newFake(t, "test-key")
	bin := f.addBin("")
	writeWorkDirFile(t, "dir1/a.txt", "a")
	writeWorkDirFile(t, "dir2/b.txt", "b")
	writeWorkDirFile(t, "plain.txt", "plain")

	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"missing folder", []string{"bin", "upload", "--bin", bin, "--archive"}, "--archive requires exactly one folder path"},
		{"multiple folders", []string{"bin", "upload", "--bin", bin, "--archive", "dir1", "dir2"}, "--archive requires exactly one folder path"},
		{"not a dir", []string{"bin", "upload", "--bin", bin, "--archive", "plain.txt"}, "is not a directory"},
		{"rename with archive", []string{"bin", "upload", "--bin", bin, "--archive", "--rename", "x", "dir1"}, "--rename cannot be used with --archive"},
		{"exclude without archive", []string{"bin", "upload", "--bin", bin, "--exclude", "*.log", "plain.txt"}, "--exclude is only valid with --archive"},
		{"no-extract with archive", []string{"bin", "upload", "--bin", bin, "--archive", "--no-extract", "dir1"}, "--no-extract cannot be used with --archive"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, stderr, err := runClient(t, nil, tc.args...)
			if err == nil {
				t.Fatalf("expected error containing %q", tc.wantErr)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr = %q, want %q", stderr, tc.wantErr)
			}
			if n := f.requestsSeen(); n != 0 {
				t.Errorf("requests = %d, want 0", n)
			}
		})
	}
}

func TestBuildArchiveLimitsAndNonRegular(t *testing.T) {
	t.Run("empty folder", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := buildArchive(dir, nil); err == nil || !strings.Contains(err.Error(), "no files") {
			t.Errorf("err = %v, want folder contains no files", err)
		}
	})

	t.Run("symlink refused", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "real.txt"), []byte("ok"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("real.txt", filepath.Join(dir, "link.txt")); err != nil {
			t.Skipf("symlinks unsupported: %v", err)
		}
		if _, err := buildArchive(dir, nil); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("err = %v, want not a regular file", err)
		}
	})

	t.Run("over 1000 entries", func(t *testing.T) {
		dir := t.TempDir()
		for i := 0; i <= int(maxArchiveEntries); i++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%04d.txt", i)), []byte("x"), 0644); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := buildArchive(dir, nil); err == nil || !strings.Contains(err.Error(), "over 1000 files") {
			t.Errorf("err = %v, want over 1000 files", err)
		}
	})

	t.Run("compressed size cap", func(t *testing.T) {
		withClientLimits(t, 512, 1<<20)
		dir := t.TempDir()
		buf := make([]byte, 500)
		if _, err := rand.Read(buf); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "a.bin"), buf, 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "b.bin"), buf, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := buildArchive(dir, nil); err == nil || !strings.Contains(err.Error(), "archive is over") {
			t.Errorf("err = %v, want archive size cap error", err)
		}
	})
}
