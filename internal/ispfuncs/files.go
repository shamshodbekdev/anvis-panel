package ispfuncs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
)

// FileAgent runs the file manager's jobs on the node, as the account.
type FileAgent interface {
	ListFiles(ctx context.Context, account, path string) ([]agent.FileEntry, bool, error)
	MakeDir(ctx context.Context, account, path string) error
	CreateFile(ctx context.Context, account, path string) error
	RenameFile(ctx context.Context, account, from, to string) error
	CopyFile(ctx context.Context, account, from, to string) error
	Chmod(ctx context.Context, account, path string, mode uint32) error
	DeleteFiles(ctx context.Context, account string, paths []string) (int, error)
	Zip(ctx context.Context, account string, paths []string, to string) error
	Extract(ctx context.Context, account, path, to string) error
	Download(ctx context.Context, account, path, spool string) (int64, error)
	Upload(ctx context.Context, account, path, spool string) (int64, error)
}

// MaxEditBytes is the largest file the editor opens (file.edit) or saves (file.save).
const MaxEditBytes = 1 << 20

func (f *Funcs) fileAgent() (FileAgent, error) {
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	fa, ok := f.Agent.(FileAgent)
	if !ok {
		return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "agent", Msg: "The node agent cannot manage files"}
	}
	return fa, nil
}

func (f *Funcs) registerFiles(srv *ispmgr.Server) {
	srv.Handle("file", f.fileList)
	srv.Handle("file.mkdir", f.fileMkdir)
	srv.Handle("file.new", f.fileNew)
	srv.Handle("file.rename", func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		return f.fileMove(ctx, c, "file.rename")
	})
	srv.Handle("file.copy", func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		return f.fileMove(ctx, c, "file.copy")
	})
	srv.Handle("file.chmod", f.fileChmod)
	srv.Handle("file.delete", f.fileDelete)
	srv.Handle("file.zip", f.fileZip)
	srv.Handle("file.extract", f.fileExtract)
	srv.Handle("file.edit", f.fileEdit)
	srv.Handle("file.save", f.fileSave)
	srv.Handle("file.download", f.fileDownload)
	srv.Handle("file.upload", f.fileUpload)
}

// fileAccount is the account whose files the call works on: a hosting account acting
// as itself or through su. Staff have no home of their own.
func (f *Funcs) fileAccount(c *ispmgr.Call) (FileAgent, string, error) {
	if c.Acting.Level != ispmgr.LevelUser {
		return nil, "", ispmgr.ErrAccess("file")
	}
	fa, err := f.fileAgent()
	return fa, c.Acting.Name, err
}

// filePath cleans a path as the panel shows it; ok is false for one the node refuses.
func filePath(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if len(v) > 4096 || strings.ContainsRune(v, 0) {
		return "", false
	}
	for _, seg := range strings.Split(v, "/") {
		if seg == ".." {
			return "", false
		}
	}
	return filepath.Clean("/" + v), true
}

func pathParam(c *ispmgr.Call, key string) (string, error) {
	p, ok := filePath(c.Req.Get(key))
	if !ok {
		return "", ispmgr.ErrValueAs(key, "Path", c.Req.Get(key), "A path inside your home directory")
	}
	return p, nil
}

func pathParams(c *ispmgr.Call, key string) ([]string, error) {
	var out []string
	for _, v := range c.Req.Params[key] {
		p, ok := filePath(v)
		if !ok || p == "/" {
			return nil, ispmgr.ErrValueAs(key, "Path", v, "A path inside your home directory")
		}
		out = append(out, p)
	}
	if len(out) == 0 || len(out) > 1000 {
		return nil, ispmgr.ErrValueAs(key, "Path", "", "1-1000 paths")
	}
	return out, nil
}

// fileError turns the node's answer into the panel's.
func fileError(err error, field, value string) error {
	var e *agent.Error
	if !errors.As(err, &e) {
		return err
	}
	switch e.Code {
	case agent.CodeInvalid:
		return &ispmgr.Error{Type: ispmgr.TypeValue, Object: field, Value: value, Msg: e.Message}
	case agent.CodeExists:
		return ispmgr.ErrExistsAs(field, "File", value)
	case agent.CodeRefused:
		return ispmgr.ErrAccess(field)
	case agent.CodeNotFound:
		return ispmgr.ErrMissedAs(field, "File", value)
	case agent.CodeBusy:
		return &ispmgr.Error{Type: ispmgr.TypeError, Object: "busy", Msg: "The server is busy, try again in a minute"}
	}
	return err
}

func (f *Funcs) fileList(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	fa, account, err := f.fileAccount(c)
	if err != nil {
		return nil, err
	}
	dir := "/"
	if c.Req.Get("path") != "" {
		if dir, err = pathParam(c, "path"); err != nil {
			return nil, err
		}
	}
	items, truncated, err := fa.ListFiles(ctx, account, dir)
	if err != nil {
		return nil, fileError(err, "path", dir)
	}
	rows := make([]ispmgr.Elem, 0, len(items))
	for _, it := range items {
		row := ispmgr.Elem{
			{Key: "name", Val: s(it.Name)}, {Key: "type", Val: s(it.Type)},
			{Key: "size", Val: s(strconv.FormatInt(it.Size, 10))},
			{Key: "mode", Val: s(fmt.Sprintf("%04o", it.Mode))},
			{Key: "mtime", Val: s(time.Unix(it.MTime, 0).UTC().Format("2006-01-02 15:04:05"))},
		}
		if it.Target != "" {
			row = append(row, ispmgr.Field{Key: "target", Val: s(it.Target)})
		}
		rows = append(rows, row)
	}
	doc := ispmgr.List("file", rows)
	doc.Fields = []ispmgr.Field{{Key: "path", Val: s(dir)}, {Key: "truncated", Val: onOff(truncated)}}
	return doc, nil
}

func (f *Funcs) fileMkdir(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	fa, account, err := f.fileAccount(c)
	if err != nil {
		return nil, err
	}
	p, err := pathParam(c, "path")
	if err != nil {
		return nil, err
	}
	err = fa.MakeDir(ctx, account, p)
	f.audit(ctx, c, "file.mkdir", account+" "+p, nil, err)
	if err != nil {
		return nil, fileError(err, "path", p)
	}
	return ispmgr.Done("file.mkdir"), nil
}

// fileNew makes an empty file (AnvisPanel's own function: the file manager's "new file");
// one that is there already is refused, never emptied.
func (f *Funcs) fileNew(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	fa, account, err := f.fileAccount(c)
	if err != nil {
		return nil, err
	}
	p, err := pathParam(c, "path")
	if err != nil {
		return nil, err
	}
	if p == "/" {
		return nil, ispmgr.ErrValueAs("path", "Path", p, "A file name")
	}
	err = fa.CreateFile(ctx, account, p)
	f.audit(ctx, c, "file.new", account+" "+p, nil, err)
	if err != nil {
		return nil, fileError(err, "path", p)
	}
	return ispmgr.Done("file.new"), nil
}

func (f *Funcs) fileMove(ctx context.Context, c *ispmgr.Call, fn string) (*ispmgr.Doc, error) {
	fa, account, err := f.fileAccount(c)
	if err != nil {
		return nil, err
	}
	from, err := pathParam(c, "from")
	if err != nil {
		return nil, err
	}
	to, err := pathParam(c, "to")
	if err != nil {
		return nil, err
	}
	if fn == "file.rename" {
		err = fa.RenameFile(ctx, account, from, to)
	} else {
		err = fa.CopyFile(ctx, account, from, to)
	}
	f.audit(ctx, c, fn, account+" "+from+" -> "+to, nil, err)
	if err != nil {
		return nil, fileError(err, "to", to)
	}
	return ispmgr.Done(fn), nil
}

func (f *Funcs) fileChmod(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	fa, account, err := f.fileAccount(c)
	if err != nil {
		return nil, err
	}
	p, err := pathParam(c, "path")
	if err != nil {
		return nil, err
	}
	mode, perr := strconv.ParseUint(strings.TrimSpace(c.Req.Get("mode")), 8, 32)
	if perr != nil || mode > 0o777 {
		return nil, ispmgr.ErrValueAs("mode", "Permissions", c.Req.Get("mode"), "Octal permission bits, e.g. 644")
	}
	err = fa.Chmod(ctx, account, p, uint32(mode))
	f.audit(ctx, c, "file.chmod", fmt.Sprintf("%s %s %04o", account, p, mode), nil, err)
	if err != nil {
		return nil, fileError(err, "path", p)
	}
	return ispmgr.Done("file.chmod"), nil
}

func (f *Funcs) fileDelete(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	fa, account, err := f.fileAccount(c)
	if err != nil {
		return nil, err
	}
	paths, err := pathParams(c, "path")
	if err != nil {
		return nil, err
	}
	n, err := fa.DeleteFiles(ctx, account, paths)
	f.audit(ctx, c, "file.delete", account+" "+strings.Join(paths, " "), nil, err)
	if err != nil {
		return nil, fileError(err, "path", "")
	}
	return ispmgr.Done("file.delete").Set("deleted", s(strconv.Itoa(n))), nil
}

func (f *Funcs) fileZip(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	fa, account, err := f.fileAccount(c)
	if err != nil {
		return nil, err
	}
	paths, err := pathParams(c, "path")
	if err != nil {
		return nil, err
	}
	to, err := pathParam(c, "to")
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(strings.ToLower(to), ".zip") {
		return nil, ispmgr.ErrValueAs("to", "Archive", to, "A .zip file name")
	}
	err = fa.Zip(ctx, account, paths, to)
	f.audit(ctx, c, "file.zip", account+" "+to, nil, err)
	if err != nil {
		return nil, fileError(err, "to", to)
	}
	return ispmgr.Done("file.zip"), nil
}

func (f *Funcs) fileExtract(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	fa, account, err := f.fileAccount(c)
	if err != nil {
		return nil, err
	}
	p, err := pathParam(c, "path")
	if err != nil {
		return nil, err
	}
	to, err := pathParam(c, "to")
	if err != nil {
		return nil, err
	}
	err = fa.Extract(ctx, account, p, to)
	f.audit(ctx, c, "file.extract", account+" "+p+" -> "+to, nil, err)
	if err != nil {
		return nil, fileError(err, "path", p)
	}
	return ispmgr.Done("file.extract"), nil
}

// spoolName is a fresh name in the spool: what the agent takes as one.
func spoolName(prefix string) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func (f *Funcs) spoolDir() (string, error) {
	if f.Spool == "" {
		return "", &ispmgr.Error{Type: ispmgr.TypeError, Object: "spool", Msg: "File transfers are not set up on this server"}
	}
	return f.Spool, nil
}

// fileEdit returns a text file's content for the editor (at most MaxEditBytes, UTF-8).
func (f *Funcs) fileEdit(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	fa, account, err := f.fileAccount(c)
	if err != nil {
		return nil, err
	}
	p, err := pathParam(c, "path")
	if err != nil {
		return nil, err
	}
	dir, err := f.spoolDir()
	if err != nil {
		return nil, err
	}
	name := spoolName("ed")
	spooled := filepath.Join(dir, name)
	defer os.Remove(spooled)
	size, err := fa.Download(ctx, account, p, name)
	if err != nil {
		return nil, fileError(err, "path", p)
	}
	if size > MaxEditBytes {
		return nil, ispmgr.ErrValueAs("path", "File", p, "Larger than 1 MiB: download it instead")
	}
	data, err := os.ReadFile(spooled)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return nil, ispmgr.ErrValueAs("path", "File", p, "Not a text file: download it instead")
	}
	return ispmgr.Form("file.edit", ispmgr.Field{Key: "path", Val: s(p)}, ispmgr.Field{Key: "content", Val: s(string(data))}), nil
}

// fileSave writes the editor's text in place of the file, at once.
func (f *Funcs) fileSave(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	fa, account, err := f.fileAccount(c)
	if err != nil {
		return nil, err
	}
	p, err := pathParam(c, "path")
	if err != nil {
		return nil, err
	}
	if p == "/" {
		return nil, ispmgr.ErrValueAs("path", "Path", p, "A file name")
	}
	content := c.Req.Get("content")
	if len(content) > MaxEditBytes || !utf8.ValidString(content) {
		return nil, ispmgr.ErrValueAs("content", "Content", "", "UTF-8 text of at most 1 MiB")
	}
	dir, err := f.spoolDir()
	if err != nil {
		return nil, err
	}
	name := spoolName("sv")
	spooled := filepath.Join(dir, name)
	if err := os.WriteFile(spooled, []byte(content), 0o600); err != nil {
		return nil, err
	}
	defer os.Remove(spooled) // the agent spends it; this is for a failure before that
	_, err = fa.Upload(ctx, account, p, name)
	f.audit(ctx, c, "file.save", account+" "+p, nil, err)
	if err != nil {
		return nil, fileError(err, "path", p)
	}
	return ispmgr.Done("file.save"), nil
}

// fileDownload sends a file of the account to the browser.
func (f *Funcs) fileDownload(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	fa, account, err := f.fileAccount(c)
	if err != nil {
		return nil, err
	}
	p, err := pathParam(c, "path")
	if err != nil {
		return nil, err
	}
	dir, err := f.spoolDir()
	if err != nil {
		return nil, err
	}
	name := spoolName("dl")
	spooled := filepath.Join(dir, name)
	defer os.Remove(spooled) // the open file stays readable; nothing is left behind
	size, err := fa.Download(ctx, account, p, name)
	if err != nil {
		return nil, fileError(err, "path", p)
	}
	file, err := os.Open(spooled)
	if err != nil {
		return nil, err
	}
	return &ispmgr.Doc{Func: "file.download", File: &ispmgr.FileBody{Name: filepath.Base(p), Size: size, Body: file}}, nil
}

// uploadName is the name an uploaded file gets: the browser's, without any directory.
func uploadName(v string) (string, bool) {
	v = strings.TrimSpace(v[strings.LastIndexAny(v, `/\`)+1:])
	if v == "" || v == "." || v == ".." || len(v) > 255 || strings.ContainsRune(v, 0) || !utf8.ValidString(v) {
		return "", false
	}
	return v, true
}

// fileUpload puts the request's file into the directory path (as name, or under the
// browser's file name), in place of a file of that name.
func (f *Funcs) fileUpload(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	fa, account, err := f.fileAccount(c)
	if err != nil {
		return nil, err
	}
	dir := "/"
	if c.Req.Get("path") != "" {
		if dir, err = pathParam(c, "path"); err != nil {
			return nil, err
		}
	}
	up := c.Req.Upload
	if up == nil {
		return nil, ispmgr.ErrValueAs("file", "File", "", "Send the file as multipart/form-data")
	}
	raw := up.Name
	if c.Req.Get("name") != "" {
		raw = c.Req.Get("name")
	}
	name, ok := uploadName(raw)
	if !ok {
		return nil, ispmgr.ErrValueAs("name", "File name", raw, "A file name")
	}
	spoolDir, err := f.spoolDir()
	if err != nil {
		return nil, err
	}
	sname := spoolName("up")
	spooled := filepath.Join(spoolDir, sname)
	out, err := os.OpenFile(spooled, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	defer os.Remove(spooled) // the agent spends it; this is for a failure before that
	_, err = io.Copy(out, up.Body)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, ispmgr.ErrValueAs("file", "File", name, "The upload was cut off or is too large")
	}
	target := filepath.Join(dir, name)
	size, err := fa.Upload(ctx, account, target, sname)
	f.audit(ctx, c, "file.upload", account+" "+target, nil, err)
	if err != nil {
		return nil, fileError(err, "path", target)
	}
	return ispmgr.Done("file.upload").Set("path", s(target)).Set("size", s(strconv.FormatInt(size, 10))), nil
}
