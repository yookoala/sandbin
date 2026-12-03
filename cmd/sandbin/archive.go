package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// compileExcludePattern compiles a glob pattern into an anchored regular expression.
// '*' matches any character except '/', '**' matches any character including '/',
// and '?' matches any single character except '/'.
func compileExcludePattern(pattern string) (*regexp.Regexp, error) {
	pat := filepath.ToSlash(strings.TrimSpace(pattern))
	pat = strings.TrimPrefix(pat, "./")
	pat = strings.TrimPrefix(pat, "/")
	if pat == "" {
		return nil, errors.New("exclude pattern cannot be empty")
	}

	var b strings.Builder
	b.WriteByte('^')
	for i := 0; i < len(pat); {
		if strings.HasPrefix(pat[i:], "**/") {
			b.WriteString("(?:.*/)?")
			i += 3
			continue
		}
		if strings.HasPrefix(pat[i:], "**") {
			b.WriteString(".*")
			i += 2
			continue
		}
		switch pat[i] {
		case '*':
			b.WriteString("[^/]*")
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(pat[i : i+1]))
		}
		i++
	}
	b.WriteByte('$')
	return regexp.Compile(b.String())
}

func compileExcludes(patterns []string) ([]*regexp.Regexp, error) {
	res := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		re, err := compileExcludePattern(p)
		if err != nil {
			return nil, err
		}
		res = append(res, re)
	}
	return res, nil
}

func matchesAny(res []*regexp.Regexp, relPath string) bool {
	for _, re := range res {
		if re.MatchString(relPath) {
			return true
		}
	}
	return false
}

// buildArchive packages folder into a temporary .tar.gz file with paths relative
// to folder, excluding any entries matched by excludes. On error any temp file is
// removed; the caller is responsible for removing the returned file on success.
func buildArchive(folder string, excludes []string) (name string, err error) {
	excludeREs, err := compileExcludes(excludes)
	if err != nil {
		return "", err
	}

	tmp, err := os.CreateTemp("", "sandbin-archive-*.tar.gz")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil || name != tmpName {
			os.Remove(tmpName)
		}
	}()

	var files, total int64
	gz := gzip.NewWriter(tmp)
	tw := tar.NewWriter(gz)
	err = filepath.WalkDir(folder, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(folder, p)
		if err != nil {
			return err
		}
		entry := filepath.ToSlash(rel)
		if entry == "." {
			return nil
		}
		if matchesAny(excludeREs, entry) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil // a bin's directories are path prefixes, not stored entries
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", entry)
		}
		if _, err := cleanUploadName(entry); err != nil {
			return fmt.Errorf("%s: %v", entry, err)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > maxBodyBytes {
			return fmt.Errorf("%s is over 100 MiB", entry)
		}
		files++
		if files > maxArchiveEntries {
			return errors.New("folder has over 1000 files")
		}
		total += info.Size()
		if total > maxExtractTotal {
			return errors.New("folder unpacks over 512 MiB")
		}
		hdr := &tar.Header{
			Name:     entry,
			Typeflag: tar.TypeReg,
			Mode:     int64(info.Mode().Perm()),
			Size:     info.Size(),
			ModTime:  info.ModTime(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(tw, f)
		return err
	})
	if err != nil {
		return "", err
	}
	if files == 0 {
		return "", errors.New("folder contains no files")
	}
	if err := tw.Close(); err != nil {
		return "", err
	}
	if err := gz.Close(); err != nil {
		return "", err
	}
	info, err := tmp.Stat()
	if err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if info.Size() > maxBodyBytes {
		return "", errors.New("archive is over 100 MiB")
	}
	name = tmpName
	return name, nil
}
