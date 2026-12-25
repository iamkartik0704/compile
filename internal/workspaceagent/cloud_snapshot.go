package workspaceagent

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// CloudSnapshotLimit bounds the data the desktop uploads and the worker retains.
const CloudSnapshotLimit = 4 << 20

func ValidateCloudRequest(req Request) error {
	if task := strings.TrimSpace(req.Task); task == "" || len(task) > maxObservation {
		return errors.New("enter a task of up to 8 KiB")
	}
	if req.Runner != "node" {
		return errors.New("cloud workspace tasks currently require the Node.js test runner")
	}
	if req.ProjectDir != "" && req.ProjectDir != "." && !permittedPath(req.ProjectDir) {
		return errors.New("use a repository-relative test directory")
	}
	return nil
}

func CaptureCloudSnapshot(ctx context.Context, dir string) ([]byte, error) {
	source, err := captureFiles(ctx, dir, CloudSnapshotLimit)
	if err != nil {
		return nil, err
	}
	size := 0
	for _, file := range source.files {
		size += len(file.content) + 512
		if size > CloudSnapshotLimit {
			return nil, errors.New("the cloud workspace snapshot exceeds 4 MiB")
		}
	}
	var out bytes.Buffer
	if err := source.archive(ctx, &out, nil); err != nil {
		return nil, err
	}
	if out.Len() > CloudSnapshotLimit {
		return nil, errors.New("the cloud workspace snapshot exceeds 4 MiB")
	}
	return out.Bytes(), nil
}

func ValidateCloudSnapshot(data []byte) error {
	_, err := loadCloudSnapshot(data)
	return err
}

func loadCloudSnapshot(data []byte) (snapshot, error) {
	invalid := errors.New("invalid cloud workspace archive")
	if len(data) == 0 || len(data) > CloudSnapshotLimit {
		return snapshot{}, invalid
	}
	source := snapshot{files: make(map[string]sourceFile)}
	dirs := make(map[string]bool)
	entries := make(map[string]bool)
	raw := bytes.NewReader(data)
	tr := tar.NewReader(raw)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || len(entries) >= maxPaths {
			return snapshot{}, invalid
		}
		name := strings.TrimSuffix(header.Name, "/")
		folded := strings.ToLower(name)
		if !utf8.ValidString(name) || !permittedPath(name) || entries[folded] ||
			(header.Typeflag != tar.TypeDir && header.Typeflag != tar.TypeReg) {
			return snapshot{}, invalid
		}
		entries[folded] = true
		if header.Typeflag == tar.TypeDir {
			dirs[name] = true
			continue
		}
		if header.Size < 0 || header.Size > int64(raw.Len()) {
			return snapshot{}, invalid
		}
		content, err := io.ReadAll(io.LimitReader(tr, CloudSnapshotLimit))
		if err != nil || len(content) != int(header.Size) {
			return snapshot{}, invalid
		}
		source.files[name] = sourceFile{content: content, mode: fs.FileMode(header.Mode) & 0o755}
		source.paths = append(source.paths, name)
	}
	if raw.Len() != 0 || len(source.paths) == 0 {
		return snapshot{}, invalid
	}
	for _, name := range source.paths {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if !dirs[parent] {
				return snapshot{}, invalid
			}
		}
	}
	slices.Sort(source.paths)
	return source, nil
}

func RunCloudSnapshot(ctx context.Context, data []byte, req Request, complete Completer, progress func(Progress), tests TestRunner) (Result, error) {
	if err := ValidateCloudRequest(req); err != nil {
		return Result{}, err
	}
	return runSnapshot(ctx, req, complete, progress, tests, func(context.Context) (snapshot, error) {
		return loadCloudSnapshot(data)
	})
}
