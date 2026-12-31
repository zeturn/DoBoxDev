package fileops

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

const (
	MaxUploadSize   = 32 << 20
	MaxDownloadSize = 200 << 20
)

type DownloadHeader struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Dir   bool   `json:"dir"`
	Error string `json:"error,omitempty"`
}

func Upload(root *os.Root, name string, replace bool, length int64, input io.Reader) Result {
	if !ValidPath(name) || name == "." {
		return pathError()
	}
	if length < 0 || length > MaxUploadSize {
		return Result{Error: "Upload a file up to 32 MB."}
	}
	dir, err := openDirectory(root, path.Dir(name), true)
	if err != nil {
		return resultError(err)
	}
	defer dir.Close()
	name = path.Base(name)
	temp := ".dobox-upload-" + rand.Text()
	file, err := dir.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return resultError(err)
	}
	defer dir.Remove(temp)
	n, err := io.Copy(file, io.LimitReader(input, length+1))
	if err != nil || n != length {
		file.Close()
		return Result{Error: "The upload did not match its declared length."}
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return resultError(err)
	}
	if replace {
		return resultError(dir.Rename(temp, name))
	}
	return resultError(dir.Link(temp, name))
}

func Download(ctx context.Context, root *os.Root, name string, output io.Writer) error {
	header, file, cleanup, err := prepareDownload(ctx, root, name)
	if err != nil {
		return json.NewEncoder(output).Encode(DownloadHeader{Error: resultError(err).Error})
	}
	defer cleanup()
	if err := json.NewEncoder(output).Encode(header); err != nil {
		return err
	}
	_, err = io.CopyN(output, contextReader{ctx, file}, header.Size)
	return err
}

func prepareDownload(ctx context.Context, root *os.Root, name string) (DownloadHeader, *os.File, func(), error) {
	if !ValidPath(name) {
		return DownloadHeader{}, nil, nil, userError(pathError().Error)
	}
	parent, err := openDirectory(root, path.Dir(name), false)
	if err != nil {
		return DownloadHeader{}, nil, nil, err
	}
	defer parent.Close()
	base := path.Base(name)
	info, err := parent.Lstat(base)
	if err != nil {
		return DownloadHeader{}, nil, nil, err
	}
	switch {
	case info.IsDir():
		dir, err := openChildDirectory(parent, base)
		if err != nil {
			return DownloadHeader{}, nil, nil, err
		}
		defer dir.Close()
		if name == "." {
			base = "workspace"
		}
		return zipDownload(ctx, root, dir, base+".zip")
	case info.Mode().IsRegular():
		file, err := openRegular(parent, base)
		if err != nil {
			return DownloadHeader{}, nil, nil, err
		}
		info, err := file.Stat()
		if err == nil && info.Mode().IsRegular() && info.Size() <= MaxDownloadSize {
			return DownloadHeader{Name: base, Size: info.Size()}, file, func() { file.Close() }, nil
		}
		file.Close()
		if err != nil {
			return DownloadHeader{}, nil, nil, err
		}
		if info.Mode().IsRegular() {
			return DownloadHeader{}, nil, nil, errDownloadSize
		}
	}
	return DownloadHeader{}, nil, nil, userError("Choose a regular file or folder to download.")
}

const errDownloadSize = userError("Download a file or folder up to 200 MB.")

type zipLimit struct {
	file      *os.File
	remaining int64
}

func (w *zipLimit) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		return 0, errDownloadSize
	}
	n, err := w.file.Write(p)
	w.remaining -= int64(n)
	return n, err
}

// zipDownload keeps the archive on the workspace disk: /tmp is small, and
// filling it makes Kubernetes evict the whole workspace.
func zipDownload(ctx context.Context, root, dir *os.Root, name string) (DownloadHeader, *os.File, func(), error) {
	if err := root.Mkdir(".dobox", 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return DownloadHeader{}, nil, nil, err
	}
	temp := ".dobox/download-" + rand.Text()
	file, err := root.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return DownloadHeader{}, nil, nil, err
	}
	// On Linux the open file outlives its name, so a killed download leaves nothing behind.
	_ = root.Remove(temp)
	cleanup := func() { file.Close(); _ = root.Remove(temp) }
	limit := zipLimit{file: file, remaining: MaxDownloadSize}
	archive := zip.NewWriter(&limit)
	budget := int64(MaxDownloadSize)
	err = zipDirectory(ctx, dir, ".", archive, &budget)
	if err == nil {
		err = archive.Close()
	}
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		cleanup()
		return DownloadHeader{}, nil, nil, err
	}
	return DownloadHeader{Name: name, Size: MaxDownloadSize - limit.remaining, Dir: true}, file, cleanup, nil
}

func zipDirectory(ctx context.Context, dir *os.Root, prefix string, archive *zip.Writer, budget *int64) error {
	folder, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer folder.Close()
	for {
		entries, readErr := folder.ReadDir(128)
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := entry.Name()
			archiveName := path.Join(prefix, filepath.ToSlash(name))
			if !ValidPath(archiveName) || (!entry.IsDir() && !entry.Type().IsRegular()) {
				continue
			}
			// ZIP keeps a central directory in memory. Count its per-entry
			// overhead along with the source data, including empty entries.
			*budget -= int64(128 + len(archiveName))
			if *budget < 0 {
				return errDownloadSize
			}
			if entry.IsDir() {
				child, err := openChildDirectory(dir, name)
				if err != nil {
					return err
				}
				if _, err = archive.Create(archiveName + "/"); err == nil {
					err = zipDirectory(ctx, child, archiveName, archive, budget)
				}
				child.Close()
				if err != nil {
					return err
				}
			} else if err := zipFile(ctx, dir, name, archiveName, archive, budget); err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func zipFile(ctx context.Context, dir *os.Root, name, archiveName string, archive *zip.Writer, budget *int64) error {
	file, err := openRegular(dir, name)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return userError("The folder changed while it was being archived.")
	}
	if info.Size() > *budget {
		return errDownloadSize
	}
	header, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	header.Name, header.Method = archiveName, zip.Deflate
	writer, err := archive.CreateHeader(header)
	if err != nil {
		return err
	}
	n, err := io.Copy(writer, io.LimitReader(contextReader{ctx, file}, *budget+1))
	*budget -= n
	if *budget < 0 || errors.Is(err, errDownloadSize) {
		return errDownloadSize
	}
	return err
}
