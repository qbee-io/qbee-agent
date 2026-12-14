// Copyright 2023 qbee.io
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// SPDX-License-Identifier: Apache-2.0

package configuration

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"go.qbee.io/agent/app/utils"
)

const (
	fileManagerDefaultDirectoryPermission = 0750
	fileManagerDefaultFilePermission      = 0640
)

// FileDistributionCacheDirectory is where the agent will download template files for processing.
const FileDistributionCacheDirectory = "file_distribution"

// SoftwareCacheDirectory is where the agent will download software packages to install.
const SoftwareCacheDirectory = "software"

// DockerContainerDirectory is where the agent will download docker related files.
const DockerContainerDirectory = "docker_containers"

// PodmanContainerDirectory is where the agent will download podman related files.
const PodmanContainerDirectory = "podman_containers"

// DockerComposeDirectory is where the agent will download docker-compose related files.
const DockerComposeDirectory = "docker_compose"

// FileMetadata is the metadata of a file.
type FileMetadata struct {
	MD5          string            `json:"md5"`
	LastModified int64             `json:"last_modified"`
	Tags         map[string]string `json:"tags,omitempty"`
	Size         int64             `json:"size,omitempty"`
}

// TemplateParameter defines a single parameter used to replace placeholder in a template.
type TemplateParameter struct {
	// Key of the parameter used in files.
	Key string `json:"key"`

	// Value of the parameter which will replace Key placeholders.
	Value string `json:"value"`
}

// ParametersMap returns TemplateParameters as map.
func templateParametersMap(templateParameters []TemplateParameter) map[string]string {
	parameters := make(map[string]string)

	for _, param := range templateParameters {
		parameters[param.Key] = param.Value
	}

	return parameters
}

const fileDigestSHA256Tag = "qbee_digest_sha256"

// SHA256 returns hex-encoded sha256 digest of the file (if present), otherwise an empty string.
func (md *FileMetadata) SHA256() string {
	if md.Tags == nil {
		return ""
	}

	return md.Tags[fileDigestSHA256Tag]
}

// downloadFile and return true when file was created. In case the right file already existed, return false.
func (srv *Service) downloadFile(ctx context.Context, label, src, dst string, file File) (bool, error) {
	var err error

	src = resolveParameters(ctx, src)
	dst = resolveParameters(ctx, dst)

	defer func() {
		if err != nil {
			ReportError(ctx, err, msgWithLabel(label, "Unable to download file %s to %s"), src, dst)
		}
	}()

	if !strings.HasPrefix(dst, "/") {
		err = fmt.Errorf("absolute file path required, got %s", dst)
		return false, err
	}

	var fileMetadata *FileMetadata
	if file.Digest != "" {
		fileMetadata = &FileMetadata{
			Tags: map[string]string{
				fileDigestSHA256Tag: file.Digest,
			},
			Size: file.Size,
		}
	} else if fileMetadata, err = srv.getFileMetadata(ctx, src); err != nil {
		return false, err
	}

	var fileReady bool
	fileReady, err = srv.downloadMetadataCompare(ctx, label, src, dst, fileMetadata)

	return fileReady, err
}

// downloadMetadataCompare downloads src to dst unless dst already matches fileMetadata.
//
// The download is staged in a private, agent-owned directory next to dst. Every operation on the
// partial file (open, write, verify, rename) goes through an os.Root anchored to dst's directory,
// so other users can't substitute files or directories by pathname (CWE-59, CWE-367).
func (srv *Service) downloadMetadataCompare(ctx context.Context, label, src, dst string, fileMetadata *FileMetadata) (bool, error) {
	if fileMetadata.Size < 0 || fileMetadata.SHA256() == "" {
		return false, fmt.Errorf("invalid file metadata for %s: file size must not be negative and SHA256 digest must be present", src)
	}

	// check if file already exists and has the right contents
	if fileReady, err := isFileReady(dst, fileMetadata); err != nil || fileReady {
		return false, err
	}

	fileCreateData, err := determineFileCreateData(dst)
	if err != nil {
		return false, fmt.Errorf("error determining local fs data: %w", err)
	}

	dstRoot, err := makeDirectoriesAnchored(filepath.Dir(dst), fileManagerDefaultDirectoryPermission, fileCreateData.uid, fileCreateData.gid)
	if err != nil {
		return false, fmt.Errorf("error opening destination directory for %s: %w", dst, err)
	}
	defer func() { _ = dstRoot.Close() }()

	partialPath := GetPartialDownloadFilePath(dst, fileMetadata.SHA256())
	partialDirName := filepath.Base(filepath.Dir(partialPath))
	partialName := filepath.Base(partialPath)

	partialDir, err := openPrivatePartialDownloadDirectory(dstRoot, partialDirName)
	if err != nil {
		return false, err
	}
	defer func() { _ = partialDir.Close() }()

	if err = removeStalePartialDownloads(partialDir, partialName); err != nil {
		return false, err
	}

	partialFile, err := openPartialDownloadFile(partialDir, partialName)
	if err != nil {
		return false, fmt.Errorf("error opening partial download %s: %w", partialPath, err)
	}
	defer func() { _ = partialFile.Close() }()

	if err = srv.resumeDownload(ctx, src, partialFile, fileMetadata.Size, fileCreateData); err != nil {
		return false, fmt.Errorf("error downloading %s to %s: %w", src, partialPath, err)
	}

	// rewind the partial file to the beginning before verifying its contents
	if _, err = partialFile.Seek(0, io.SeekStart); err != nil {
		return false, err
	}

	valid, err := isFileReadyFd(partialFile, fileMetadata)
	if err != nil {
		return false, err
	}

	if !valid {
		_ = partialDir.Remove(partialName)
		_ = dstRoot.Remove(partialDirName)
		return false, fmt.Errorf("downloaded file is incomplete or has invalid contents")
	}

	if err = installPartialDownload(dstRoot, partialDir, partialFile, dst, fileCreateData); err != nil {
		return false, err
	}

	if err = dstRoot.Remove(partialDirName); err != nil {
		ReportWarning(ctx, err, "Unable to remove partial download directory %s", filepath.Dir(partialPath))
	}

	ReportInfo(ctx, nil, msgWithLabel(label, "Successfully downloaded file %s to %s"), src, dst)

	return true, nil
}

// openPartialDownloadFile opens (or creates) the regular file name within dir.
// O_RDWR makes opening a planted FIFO non-blocking on Linux; it is then rejected as non-regular.
func openPartialDownloadFile(dir *os.Root, name string) (*os.File, error) {
	// os.Root resolves symlinks itself, so a pre-existing symlink must be rejected explicitly.
	if info, err := dir.Lstat(name); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	file, err := dir.OpenFile(name, os.O_RDWR|os.O_CREATE, fileManagerDefaultFilePermission)
	if err != nil {
		return nil, err
	}

	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}

	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("%s is not a regular file", name)
	}

	return file, nil
}

// resumeDownload appends the missing part of src to partialFile, starting over if it is larger than size.
func (srv *Service) resumeDownload(ctx context.Context, src string, partialFile *os.File, size int64, fileCreateData *fileCreateData) error {
	info, err := partialFile.Stat()
	if err != nil {
		return err
	}

	offset := info.Size()
	// requesting bytes beyond a complete file would fail with HTTP 416
	if offset == size {
		return nil
	}

	if offset > size {
		if err = partialFile.Truncate(0); err != nil {
			return err
		}
		offset = 0
	}

	bytesAvail, err := diskSpaceAvailable(fileCreateData.path)
	if err != nil {
		return err
	}

	remaining := size - offset
	if bytesAvail < freeDiskOverhead || remaining > bytesAvail-freeDiskOverhead {
		return fmt.Errorf("not enough disk space: need %d bytes plus %d bytes overhead, have %d bytes", remaining, freeDiskOverhead, bytesAvail)
	}

	srcFile, err := srv.getFile(ctx, src, offset)
	if err != nil {
		return err
	}
	defer func() { _ = srcFile.Close() }()

	if _, err = partialFile.Seek(offset, io.SeekStart); err != nil {
		return err
	}

	_, err = io.CopyN(partialFile, srcFile, remaining)

	return err
}

// installPartialDownload sets ownership of the verified partialFile and renames it to dst.
//
// The rename is issued with renameat(2) against the already-open directory descriptors, so neither
// the staging directory nor dst's directory is resolved by name at rename time. That removes the
// window in which either could be swapped for a symlink or another directory after being verified
// (CWE-59, CWE-367).
func installPartialDownload(dstRoot, partialDir *os.Root, partialFile *os.File, dst string, fileCreateData *fileCreateData) error {
	if err := partialFile.Chown(fileCreateData.uid, fileCreateData.gid); err != nil {
		return fmt.Errorf("error setting owner on %s: %w", dst, err)
	}

	if err := partialFile.Chmod(fileManagerDefaultFilePermission); err != nil {
		return fmt.Errorf("error setting permissions on %s: %w", dst, err)
	}

	partialDirFile, err := partialDir.Open(".")
	if err != nil {
		return fmt.Errorf("error opening partial download directory for %s: %w", dst, err)
	}
	defer func() { _ = partialDirFile.Close() }()

	dstDirFile, err := dstRoot.Open(".")
	if err != nil {
		return fmt.Errorf("error opening destination directory for %s: %w", dst, err)
	}
	defer func() { _ = dstDirFile.Close() }()

	oldName := filepath.Base(partialFile.Name())

	err = unix.Renameat(int(partialDirFile.Fd()), oldName, int(dstDirFile.Fd()), filepath.Base(dst))
	if err != nil {
		return fmt.Errorf("error renaming partial download to %s: %w", dst, err)
	}

	return nil
}

const localFileSchema = "file://"

// getLocalFile returns file read-closer for a file on the local filesystem.
func getLocalFile(src string, offset int64) (io.ReadCloser, error) {
	fp, err := os.Open(strings.TrimPrefix(src, localFileSchema))
	if err != nil {
		return nil, err
	}

	if offset > 0 {
		if _, err := fp.Seek(offset, io.SeekStart); err != nil {
			_ = fp.Close()
			return nil, err
		}
	}

	return fp, nil
}

// getFile returns file reader for a file in file manager.
func (srv *Service) getFile(ctx context.Context, src string, offset int64) (io.ReadCloser, error) {
	if strings.HasPrefix(src, localFileSchema) {
		return getLocalFile(src, offset)
	}

	return srv.getFileFromAPI(ctx, src, offset)
}

// getFileMetadataFromLocal returns metadata for a file on the local filesystem.
func (srv *Service) getFileMetadataFromLocal(src string) (*FileMetadata, error) {
	fp, err := os.Open(strings.TrimPrefix(src, localFileSchema))
	if err != nil {
		return nil, fmt.Errorf("error opening file %s: %w", src, err)
	}

	defer func() { _ = fp.Close() }()

	var fileInfo os.FileInfo
	if fileInfo, err = fp.Stat(); err != nil {
		return nil, fmt.Errorf("error getting file metadata %s: %w", src, err)
	}

	digest := sha256.New()
	if _, err = io.Copy(digest, fp); err != nil {
		return nil, fmt.Errorf("error calculating file checksum %s: %w", src, err)
	}

	hexDigest := hex.EncodeToString(digest.Sum(nil))

	fileMetadata := &FileMetadata{
		LastModified: fileInfo.ModTime().Unix(),
		Tags: map[string]string{
			fileDigestSHA256Tag: hexDigest,
		},
		Size: fileInfo.Size(),
	}

	return fileMetadata, nil
}

// getFileMetadata returns metadata for a file in the file manager.
func (srv *Service) getFileMetadata(ctx context.Context, src string) (*FileMetadata, error) {
	if strings.HasPrefix(src, localFileSchema) {
		return srv.getFileMetadataFromLocal(src)
	}

	return srv.getFileMetadataFromAPI(ctx, src)
}

// downloadTemplateFile and execute - returns true if file template was executed and resulted in a new dst file.
func (srv *Service) downloadTemplateFile(
	ctx context.Context,
	label string,
	src string,
	dst string,
	file File,
	params map[string]string,
) (bool, error) {
	var err error

	src = resolveParameters(ctx, src)
	dst = resolveParameters(ctx, dst)

	for key := range params {
		params[key] = resolveParameters(ctx, params[key])
	}

	defer func() {
		if err != nil {
			ReportError(ctx, err, msgWithLabel(label, "Unable to render template file %s to %s."), src, dst)
		}
	}()

	var cacheSrc string

	if strings.HasPrefix(src, localFileSchema) {
		cacheSrc = strings.TrimPrefix(src, localFileSchema)
	} else {
		cacheSrc = filepath.Join(srv.cacheDirectory, FileDistributionCacheDirectory, src)

		if _, err = srv.downloadFile(ctx, label, src, cacheSrc, file); err != nil {
			return false, err
		}
	}

	var sha256digest string
	if sha256digest, err = calculateTemplateDigest(cacheSrc, params); err != nil {
		return false, err
	}

	fileMetadata := &FileMetadata{
		Tags: map[string]string{
			fileDigestSHA256Tag: sha256digest,
		},
	}

	var fileReady bool
	if fileReady, err = isFileReady(dst, fileMetadata); err != nil || fileReady {
		return false, err
	}

	fileCreateData, err := determineFileCreateData(dst)
	if err != nil {
		return false, fmt.Errorf("error determining local fs data: %w", err)
	}

	var srcFile io.ReadCloser
	if srcFile, err = os.Open(cacheSrc); err != nil {
		return false, fmt.Errorf("error opening template file %s: %w", cacheSrc, err)
	}

	defer func() { _ = srcFile.Close() }()

	var dstFile io.WriteCloser
	if dstFile, err = createFile(dst, fileCreateData, fileManagerDefaultFilePermission, true); err != nil {
		return false, err
	}

	defer func() { _ = dstFile.Close() }()

	if err = renderTemplate(srcFile, params, dstFile); err != nil {
		return false, err
	}

	ReportInfo(ctx, nil, msgWithLabel(label, "Successfully rendered template file %s to %s"), src, dst)

	return true, nil
}

const templateMaxTokenSize = 20 * 1024 * 1024 // 20MB for single-line-files

// renderTemplate to destination based on source reader and provided parameters.
func renderTemplate(src io.Reader, params map[string]string, dst io.Writer) error {
	scanner := bufio.NewScanner(src)
	scanner.Split(templateScanner)
	scanner.Buffer(nil, templateMaxTokenSize)

	lineNo := 0
	for scanner.Scan() {
		lineNo++

		if err := scanner.Err(); err != nil {
			return fmt.Errorf("cannot read line %d: %w", lineNo, err)
		}

		line := scanner.Bytes()

		renderedLine, err := renderTemplateLine(line, params)
		if err != nil {
			return fmt.Errorf("error rendering line %d: %w", lineNo, err)
		}

		if _, err = dst.Write(renderedLine); err != nil {
			return fmt.Errorf("cannot write line %d: %w", lineNo, err)
		}
	}

	return nil
}

const (
	templateLeftDelimiter  = "{{"
	templateRightDelimiter = "}}"
)

// renderTemplateLine renders a single line of a template based on provided parameters.
func renderTemplateLine(line []byte, params map[string]string) ([]byte, error) {
	result := make([]byte, 0, len(line))

	for len(line) > 0 {
		leftDelimiterIndex := bytes.Index(line, []byte(templateLeftDelimiter))

		// if no tags found, add remainder of the line to the result and return
		if leftDelimiterIndex < 0 {
			result = append(result, line...)
			return result, nil
		}

		// copy bytes before the tag without any modifications
		result = append(result, line[:leftDelimiterIndex]...)

		// advance line to the start of the left delimiter
		line = line[leftDelimiterIndex:]

		// find right delimiter
		rightDelimiterIndex := bytes.Index(line, []byte(templateRightDelimiter))

		// if no closing delimiter found, add a warning and return remaining result
		if rightDelimiterIndex < 0 {
			result = append(result, line...)
			return result, nil
		}

		// extract tag name
		tag := bytes.TrimSpace(line[len(templateLeftDelimiter):rightDelimiterIndex])

		// identify tag value
		value, ok := params[string(tag)]
		if ok {
			// for known tags, replace with its value int the result
			result = append(result, []byte(value)...)
		} else {
			// otherwise copy the tag to the result
			result = append(result, line[:rightDelimiterIndex+len(templateRightDelimiter)]...)
		}

		// advance the line to after the right delimiter for further processing
		line = line[rightDelimiterIndex+len(templateRightDelimiter):]
	}

	return result, nil
}

// templateScanner works like bufio.ScanLines, but preserves new-line characters.
func templateScanner(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}

	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		// We have a full newline-terminated line.
		return i + 1, data[0 : i+1], nil
	}

	// If we're at EOF, we have a final, non-terminated line. Return it.
	if atEOF {
		return len(data), data, nil
	}

	// Request more data.
	return 0, nil, nil
}

// calculateTemplateDigest calculate SHA256 digest of a rendered template.
func calculateTemplateDigest(src string, params map[string]string) (string, error) {
	digest := sha256.New()

	srcFile, err := os.Open(src)
	if err != nil {
		return "", fmt.Errorf("error opening template file %s: %w", src, err)
	}

	defer func() { _ = srcFile.Close() }()

	if err = renderTemplate(srcFile, params, digest); err != nil {
		return "", fmt.Errorf("digest calculation of the template file %s failed: %w", src, err)
	}

	hexDigest := hex.EncodeToString(digest.Sum(nil))

	return hexDigest, nil
}

// createFile under provided path and with provided uid and gid.
//
// The directory is opened via makeDirectoriesAnchored and the file is created through that
// os.Root, so no path-based lookup happens between directory creation and file open. A
// pre-existing symlink at the final component is rejected explicitly, since os.Root follows
// symlinks that stay within the root. Together this closes the TOCTOU window in which a
// directory component or the destination itself could be swapped for a symlink after being
// checked (CWE-59, CWE-367).
func createFile(path string, fileCreateData *fileCreateData, permission os.FileMode, truncate bool) (*os.File, error) {
	dirPath := filepath.Dir(path)
	name := filepath.Base(path)

	root, err := makeDirectoriesAnchored(dirPath, fileManagerDefaultDirectoryPermission, fileCreateData.uid, fileCreateData.gid)
	if err != nil {
		return nil, fmt.Errorf("error opening destination directory for %s: %w", path, err)
	}
	defer func() { _ = root.Close() }()

	if info, lerr := root.Lstat(name); lerr == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("error creating file %s: %s is not a regular file", path, name)
	} else if lerr != nil && !errors.Is(lerr, fs.ErrNotExist) {
		return nil, fmt.Errorf("error creating file %s: %w", path, lerr)
	}

	openFlags := os.O_RDWR | os.O_CREATE | unix.O_NOFOLLOW

	if truncate {
		openFlags = openFlags | os.O_TRUNC
	}

	file, err := root.OpenFile(name, openFlags, permission)
	if err != nil {
		return nil, fmt.Errorf("error creating file %s: %w", path, err)
	}

	if info, serr := file.Stat(); serr != nil {
		_ = file.Close()
		return nil, fmt.Errorf("error creating file %s: %w", path, serr)
	} else if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("error creating file %s: %s is not a regular file", path, name)
	}

	if err = file.Chown(fileCreateData.uid, fileCreateData.gid); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("error setting owner on %s: %w", path, err)
	}

	return file, nil
}

// writeFileAnchored (over)writes name under path with data.
//
// The directory is opened via makeDirectoriesAnchored and the write goes through that os.Root, with
// a pre-existing symlink at the final component rejected explicitly, so neither a directory
// component nor the destination file can be swapped for a symlink to redirect the write (CWE-59,
// CWE-367). Used for agent-managed state files whose directory may not exist yet.
func writeFileAnchored(path string, data []byte, dirPermission, filePermission os.FileMode) error {
	dirPath := filepath.Dir(path)
	name := filepath.Base(path)

	root, err := makeDirectoriesAnchored(dirPath, dirPermission, os.Geteuid(), os.Getegid())
	if err != nil {
		return fmt.Errorf("error opening directory for %s: %w", path, err)
	}
	defer func() { _ = root.Close() }()

	if info, lerr := root.Lstat(name); lerr == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("error writing file %s: %s is not a regular file", path, name)
	} else if lerr != nil && !errors.Is(lerr, fs.ErrNotExist) {
		return fmt.Errorf("error writing file %s: %w", path, lerr)
	}

	// Open without O_TRUNC and with O_NONBLOCK so that if the destination was replaced by a FIFO
	// between the Lstat check above and this open, the open doesn't block waiting for a reader and
	// doesn't write any data into a pipe before the regular-file check below runs. Only after
	// confirming the opened descriptor refers to a regular file do we truncate and write to it,
	// closing the TOCTOU window between the check and the open (CWE-367).
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|unix.O_NOFOLLOW|unix.O_NONBLOCK, filePermission)
	if err != nil {
		return fmt.Errorf("error writing file %s: %w", path, err)
	}

	if info, serr := file.Stat(); serr != nil {
		_ = file.Close()
		return fmt.Errorf("error writing file %s: %w", path, serr)
	} else if !info.Mode().IsRegular() {
		_ = file.Close()
		return fmt.Errorf("error writing file %s: %s is not a regular file", path, name)
	}

	if truncErr := file.Truncate(0); truncErr != nil {
		_ = file.Close()
		return fmt.Errorf("error writing file %s: %w", path, truncErr)
	}

	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return fmt.Errorf("error writing file %s: %w", path, writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("error closing file %s: %w", path, closeErr)
	}

	return nil
}

// writeFileAtomic replaces the file at path with data, so that the file has either its previous or its new contents,
// also after a crash or a power loss. Used for agent-managed state files whose directory may not exist yet.
//
// It follows git's lockfile API (https://git-scm.com/docs/api-lockfile): the data is written to "<name>.lock", which
// is created exclusively and synced to disk, and then renamed over the file. The directory is synced afterwards, so
// that the rename is durable as well. If writing fails, the lock file is removed and the file is left unchanged.
// A lock file left by an interrupted write is removed first: the agent's execution lock (see acquireLock) ensures
// that only one agent process writes state files.
//
// Like writeFileAnchored, the directory is opened via makeDirectoriesAnchored and all operations go through that
// os.Root, so a directory component can't be swapped for a symlink to redirect the write (CWE-59, CWE-367). The lock
// file is created with O_EXCL|O_NOFOLLOW, and the rename replaces a symlink at the destination instead of following
// it.
func writeFileAtomic(path string, data []byte, dirPermission, filePermission os.FileMode) error {
	name := filepath.Base(path)
	lockName := name + ".lock"

	root, err := makeDirectoriesAnchored(filepath.Dir(path), dirPermission, os.Geteuid(), os.Getegid())
	if err != nil {
		return fmt.Errorf("error opening directory for %s: %w", path, err)
	}
	defer func() { _ = root.Close() }()

	// remove a lock file left by an interrupted write (a symlink is removed, not followed)
	if err := root.Remove(lockName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("error removing stale lock file for %s: %w", path, err)
	}

	lockFile, err := root.OpenFile(lockName, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, filePermission)
	if err != nil {
		return fmt.Errorf("error creating lock file for %s: %w", path, err)
	}

	_, writeErr := lockFile.Write(data)
	if writeErr == nil {
		writeErr = lockFile.Sync()
	}
	closeErr := lockFile.Close()

	if writeErr == nil && closeErr == nil {
		writeErr = root.Rename(lockName, name)
	}

	if writeErr != nil || closeErr != nil {
		_ = root.Remove(lockName)
		return fmt.Errorf("error writing file %s: %w", path, errors.Join(writeErr, closeErr))
	}

	if err := syncRootDirectory(root); err != nil {
		return fmt.Errorf("error syncing directory of %s: %w", path, err)
	}

	return nil
}

// syncRootDirectory syncs the directory of root to disk.
func syncRootDirectory(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()

	return dir.Sync()
}

// isFileReady returns true if provided file exists and has expected contents.
func isFileReady(path string, fileMetadata *FileMetadata) (bool, error) {
	fd, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}

		return false, fmt.Errorf("checking if file is ready failed: %w", err)
	}

	defer func() { _ = fd.Close() }()

	return isFileReadyFd(fd, fileMetadata)
}

// isFileReadyFd returns true if the contents read from fd match fileMetadata's expected digest.
func isFileReadyFd(fd *os.File, fileMetadata *FileMetadata) (bool, error) {
	var expectedHexDigest string
	var digest hash.Hash

	if fileMetadata.SHA256() == "" {
		return false, fmt.Errorf("no SHA256 digest available for file %s", fd.Name())
	}

	expectedHexDigest = fileMetadata.SHA256()
	digest = sha256.New()

	if _, err := io.Copy(digest, fd); err != nil {
		return false, fmt.Errorf("calculating local file checksum failed: %w", err)
	}

	calculatedHexDigest := hex.EncodeToString(digest.Sum(nil))

	fileIsReady := calculatedHexDigest == expectedHexDigest

	return fileIsReady, nil
}

const freeDiskOverhead = 1024 * 1024 * 1 // 1MB

type fileCreateData struct {
	path string
	uid  int
	gid  int
}

// determineFileCreateData detects uid and gid for the path.
func determineFileCreateData(dst string) (*fileCreateData, error) {

	var fileStat unix.Stat_t
	if err := unix.Stat(dst, &fileStat); err != nil {
		// if path doesn't exist, try to determine owner of the parent directory
		if errors.Is(err, fs.ErrNotExist) {
			parentDirPath := filepath.Dir(dst)

			if parentDirPath == dst {
				// this should never happen, but in case it does, use the process uid/gid
				return &fileCreateData{
					path: dst,
					uid:  os.Geteuid(),
					gid:  os.Getgid(),
				}, nil
			}

			return determineFileCreateData(parentDirPath)
		}

		return nil, fmt.Errorf("cannot check file create data: %s - %w", dst, err)
	}

	// if file exists, use its uid/gid
	return &fileCreateData{
		uid:  int(fileStat.Uid),
		gid:  int(fileStat.Gid),
		path: dst,
	}, nil
}

// diskSpaceAvailable returns the number of free bytes on the filesystem containing path.
func diskSpaceAvailable(path string) (int64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, fmt.Errorf("cannot check disk space: %s - %w", path, err)
	}

	return int64(stat.Bavail) * int64(stat.Bsize), nil
}

// makeDirectories checks if all directories for the dst file exist, if not, create them with provided owner and group.
// Symlinked path components (e.g. an attacker's ~/.ssh pointing at /root/.ssh) are rejected (CWE-59).
func makeDirectories(dst string, permissions os.FileMode, uid, gid int) error {
	if dst == "/" {
		return nil
	}

	dirPath := filepath.Dir(dst)

	root, err := makeDirectoriesAnchored(dirPath, permissions, uid, gid)
	if err != nil {
		return fmt.Errorf("cannot create directory %s: %w", dirPath, err)
	}

	return root.Close()
}

// makeDirectoriesAnchored opens dirPath as an os.Root, creating missing components with the provided owner.
// Each component is created and reopened through its already-open parent, never by pathname, so it
// cannot be swapped out after a path-based check (CWE-59, CWE-367).
func makeDirectoriesAnchored(dirPath string, permissions os.FileMode, uid, gid int) (*os.Root, error) {
	root, err := openRootAnchor(dirPath)
	if err != nil {
		return nil, err
	}

	for _, name := range pathComponents(dirPath) {
		next, err := ensureSubdirectoryAnchored(root, name, permissions, uid, gid)
		_ = root.Close()
		if err != nil {
			return nil, err
		}

		root = next
	}

	return root, nil
}

// ensureSubdirectoryAnchored opens the directory name within parent, creating it with the given
// owner first if missing. A directory that already existed keeps its current owner.
func ensureSubdirectoryAnchored(parent *os.Root, name string, permissions os.FileMode, uid, gid int) (*os.Root, error) {
	err := parent.Mkdir(name, permissions)
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("cannot create directory %s: %w", name, err)
	}

	dir, openErr := openSubdirectoryAnchored(parent, name)
	if openErr != nil {
		return nil, openErr
	}

	// a directory that already existed keeps its current owner
	if errors.Is(err, fs.ErrExist) {
		return dir, nil
	}

	// newly created directory should be owned by the agent
	if err = verifyOwnedByAgent(dir); err != nil {
		_ = dir.Close()
		return nil, fmt.Errorf("directory %s was replaced after creating it: %w", name, err)
	}

	// change the ownership of the newly created directory to the specified uid and gid
	if err = dir.Chown(".", uid, gid); err != nil {
		_ = dir.Close()
		return nil, fmt.Errorf("cannot change owner of %s: %w", name, err)
	}

	return dir, nil
}

// verifyOwnedByAgent fails if dir isn't owned by the agent's effective user, e.g. because it was
// swapped out right after being created.
func verifyOwnedByAgent(dir *os.Root) error {
	dirFile, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dirFile.Close() }()

	var stat unix.Stat_t
	if err = unix.Fstat(int(dirFile.Fd()), &stat); err != nil {
		return err
	}

	if int(stat.Uid) != os.Geteuid() {
		return fmt.Errorf("not owned by the agent")
	}

	return nil
}

const (
	templateHostTag = "$(sys.host)"
)

// resolveSourcePath using system tags.
func resolveSourcePath(path string) (string, error) {
	if !strings.Contains(path, templateHostTag) {
		return path, nil
	}

	hostname, err := utils.Hostname()
	if err != nil {
		return "", fmt.Errorf("error getting hostname: %w", err)
	}

	path = strings.ReplaceAll(path, templateHostTag, hostname)

	return path, nil
}

// resolveDestinationPath check if the destination path is a directory and returns the path with the source basename
func resolveDestinationPath(source, destination string) (string, error) {
	if destination == "" {
		return "", fmt.Errorf("destination path is empty")
	}

	fileInfo, err := os.Stat(destination)

	if err != nil {
		// Check if the destination path is a directory
		if destination[len(destination)-1:] == string(os.PathSeparator) {
			return "", fmt.Errorf("destination path %s is a directory", destination)
		}

		if os.IsNotExist(err) {
			// destination doesn't exist, use it as is if it doesn't end with a path separator
			return destination, nil
		}
		return "", err
	}

	if fileInfo.IsDir() {
		// is a directory
		baseName := filepath.Base(source)
		return filepath.Join(destination, baseName), nil
	}
	return destination, nil
}

const partialDownloadSuffix = ".part"
const partialDownloadDirectorySuffix = ".qbee-partials"
const partialDownloadDirectoryPermission = 0700

// GetPartialDownloadFilePath returns <dir>/.<sha256(basename)>.qbee-partials/<sha256(digest)>.part for path.
// Hashing keeps names within NAME_MAX and free of path separators from untrusted input.
func GetPartialDownloadFilePath(path, digest string) string {
	directory := fmt.Sprintf(".%x%s", sha256.Sum256([]byte(filepath.Base(path))), partialDownloadDirectorySuffix)
	name := fmt.Sprintf("%x%s", sha256.Sum256([]byte(digest)), partialDownloadSuffix)

	return filepath.Join(filepath.Dir(path), directory, name)
}

// openPrivatePartialDownloadDirectory creates (if needed) and opens the 0700, agent-owned
// directory dirName within parent.
func openPrivatePartialDownloadDirectory(parent *os.Root, dirName string) (*os.Root, error) {
	if err := parent.Mkdir(dirName, partialDownloadDirectoryPermission); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("error creating partial download directory %s: %w", dirName, err)
	}

	dir, err := openSubdirectoryAnchored(parent, dirName)
	if err != nil {
		return nil, fmt.Errorf("error opening partial download directory %s: %w", dirName, err)
	}

	if err = verifyOwnedByAgent(dir); err != nil {
		_ = dir.Close()
		return nil, fmt.Errorf("partial download directory %s is not owned by the agent: %w", dirName, err)
	}

	if err = dir.Chmod(".", partialDownloadDirectoryPermission); err != nil {
		_ = dir.Close()
		return nil, fmt.Errorf("error securing partial download directory %s: %w", dirName, err)
	}

	return dir, nil
}

// openDirectoryAnchored opens dirPath as an os.Root, resolving it relative to the filesystem
// root one component at a time. Symlinked path components are rejected rather than traversed.
func openDirectoryAnchored(dirPath string) (*os.Root, error) {
	root, err := openRootAnchor(dirPath)
	if err != nil {
		return nil, err
	}

	for _, name := range pathComponents(dirPath) {
		next, err := openSubdirectoryAnchored(root, name)
		_ = root.Close()
		if err != nil {
			return nil, err
		}

		root = next
	}

	return root, nil
}

// openRootAnchor opens the filesystem root (or cwd, for a relative dirPath) as an os.Root, ready
// for its components to be resolved one at a time.
func openRootAnchor(dirPath string) (*os.Root, error) {
	if filepath.IsAbs(dirPath) {
		return os.OpenRoot(string(filepath.Separator))
	}

	return os.OpenRoot(".")
}

// pathComponents splits dirPath into its non-empty path components.
func pathComponents(dirPath string) []string {
	dirPath = strings.Trim(filepath.Clean(dirPath), string(filepath.Separator))
	if dirPath == "" || dirPath == "." {
		return nil
	}

	return strings.Split(dirPath, string(filepath.Separator))
}

// openSubdirectoryAnchored opens the directory name within root, refusing to traverse a symlink.
// The opened directory is compared with the inspected entry, so it cannot be swapped in between
// the check and the open (CWE-59, CWE-367).
func openSubdirectoryAnchored(root *os.Root, name string) (*os.Root, error) {
	linkInfo, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}

	if linkInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("refusing to traverse symlinked path component %s", name)
	}

	if !linkInfo.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", name)
	}

	subRoot, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}

	openedInfo, err := subRoot.Stat(".")
	if err != nil {
		_ = subRoot.Close()
		return nil, err
	}

	if !os.SameFile(linkInfo, openedInfo) {
		_ = subRoot.Close()
		return nil, fmt.Errorf("path component %s was replaced while opening it", name)
	}

	return subRoot, nil
}

// removeStalePartialDownloads removes partial downloads within dir left over from a previous
// attempt made for a different digest, keeping only keepName.
func removeStalePartialDownloads(dir *os.Root, keepName string) error {
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return fmt.Errorf("error listing partial download directory: %w", err)
	}

	for _, entry := range entries {
		name := entry.Name()
		if name == keepName || entry.IsDir() || !strings.HasSuffix(name, partialDownloadSuffix) {
			continue
		}

		// remove the stale partial download
		if err = dir.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("error removing stale partial download %s: %w", name, err)
		}
	}

	return nil
}
