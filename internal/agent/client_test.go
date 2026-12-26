package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/web"
)

// fakeAgent answers like anvis-agent; handler gets (op, args) and returns result or error.
type fakeAgent struct {
	path    string
	conns   atomic.Int32
	handler func(op string, args map[string]any) (any, *Error)
}

func startFake(t *testing.T, h func(op string, args map[string]any) (any, *Error)) *fakeAgent {
	t.Helper()
	f := &fakeAgent{path: filepath.Join(t.TempDir(), "agent.sock"), handler: h}
	ln, err := net.Listen("unix", f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.conns.Add(1)
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeAgent) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var req struct {
			ID   string         `json:"id"`
			Node string         `json:"node"`
			Op   string         `json:"op"`
			Args map[string]any `json:"args"`
		}
		_ = json.Unmarshal(line, &req)
		res, e := f.handler(req.Op, req.Args)
		resp := map[string]any{"id": req.ID, "ok": e == nil}
		if e != nil {
			resp["error"] = e
		} else {
			resp["result"] = res
		}
		b, _ := json.Marshal(resp)
		if _, err := c.Write(append(b, '\n')); err != nil {
			return
		}
	}
}

func TestCallsAndPooling(t *testing.T) {
	f := startFake(t, func(op string, a map[string]any) (any, *Error) {
		switch op {
		case "account.ensure":
			return map[string]any{"name": a["name"], "uid": 1001, "gid": 1001, "home": "/var/www/x/data"}, nil
		case "account.verify_password":
			return map[string]any{"ok": a["password"] == "right", "legacy": true}, nil
		case "account.lock":
			if a["kill_processes"] != true {
				return nil, &Error{Code: CodeInvalid, Message: "kill_processes missing"}
			}
			return map[string]any{}, nil
		}
		return nil, &Error{Code: CodeUnsupported, Message: "unknown"}
	})
	c := &Client{Socket: f.path, MaxIdle: 4}
	defer c.Close()
	ctx := context.Background()

	acc, err := c.EnsureAccount(ctx, "uxs1", "", "pw")
	if err != nil || acc.UID != 1001 || acc.Home != "/var/www/x/data" {
		t.Fatalf("%+v %v", acc, err)
	}
	ok, legacy, err := c.VerifyPassword(ctx, "uxs1", "right")
	if err != nil || !ok || !legacy {
		t.Fatalf("verify %v %v %v", ok, legacy, err)
	}
	if err := c.Lock(ctx, "uxs1"); err != nil {
		t.Fatal(err)
	}
	err = c.Call(ctx, "exec", nil, nil)
	if !IsCode(err, CodeUnsupported) {
		t.Fatalf("error mapping: %v", err)
	}
	if got := f.conns.Load(); got != 1 {
		t.Fatalf("sequential calls used %d connections, want 1 (pooled)", got)
	}

	// concurrency: many callers, bounded idle pool, every answer matched to its request
	var wg sync.WaitGroup
	var bad atomic.Int32
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			pw := "wrong"
			if i%2 == 0 {
				pw = "right"
			}
			ok, _, err := c.VerifyPassword(ctx, "uxs1", pw)
			if err != nil || ok != (i%2 == 0) {
				bad.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if bad.Load() != 0 {
		t.Fatalf("%d mismatched answers", bad.Load())
	}
	c.mu.Lock()
	idle := len(c.idle)
	c.mu.Unlock()
	if idle > 4 {
		t.Fatalf("idle pool %d > MaxIdle", idle)
	}
}

func TestUnavailableAndTimeout(t *testing.T) {
	c := &Client{Socket: filepath.Join(t.TempDir(), "missing.sock")}
	if err := c.Call(context.Background(), "ping", nil, nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing socket: %v", err)
	}
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	f := startFake(t, func(string, map[string]any) (any, *Error) { <-block; return nil, nil })
	c = &Client{Socket: f.path, Timeout: 100 * time.Millisecond}
	start := time.Now()
	err := c.Call(context.Background(), "ping", nil, nil)
	if !errors.Is(err, ErrUnavailable) || time.Since(start) > 2*time.Second {
		t.Fatalf("timeout: %v after %v", err, time.Since(start))
	}
}

// The web helpers send what the agent's structures accept and read back its answers.
func TestWebHelpers(t *testing.T) {
	var got sync.Map
	f := startFake(t, func(op string, args map[string]any) (any, *Error) {
		got.Store(op, args)
		switch op {
		case "web.apply", "web.remove", "cert.install":
			return map[string]any{"changed": true}, nil
		case "cert.selfsigned":
			return map[string]any{"created": false}, nil
		case "cert.delete":
			return map[string]any{"deleted": true}, nil
		}
		return nil, &Error{Code: "unsupported"}
	})
	c := &Client{Socket: f.path}
	defer c.Close()
	ctx := context.Background()
	five := 5
	site := web.Site{Account: "u1", Name: "a.uz", Aliases: []string{"www.a.uz"}, Docroot: "www/a.uz",
		Email: "w@a.uz", Active: true, Backend: web.Backend{Kind: "static"}, WWWRedirect: "none",
		GzipLevel: &five, StaticExt: []string{"css"}}
	if ch, err := c.WebApply(ctx, site); err != nil || !ch {
		t.Fatal(ch, err)
	}
	a, _ := got.Load("web.apply")
	s := a.(map[string]any)["site"].(map[string]any)
	if s["name"] != "a.uz" || s["docroot"] != "www/a.uz" || s["gzip_level"] != float64(5) {
		t.Fatalf("%v", s)
	}
	if _, ok := s["tls"]; ok {
		t.Error("tls sent without a certificate")
	}
	if ch, err := c.WebRemove(ctx, "u1", "a.uz"); err != nil || !ch {
		t.Fatal(ch, err)
	}
	if cr, err := c.SelfSignedCert(ctx, "u1", "a.uz", []string{"a.uz"}); err != nil || cr {
		t.Fatal(cr, err)
	}
	a, _ = got.Load("cert.selfsigned")
	if a.(map[string]any)["name"] != "a.uz" {
		t.Fatalf("%v", a)
	}
	if ch, err := c.InstallCert(ctx, "u1", "a.uz_le1", []byte("C"), nil, []byte("K")); err != nil || !ch {
		t.Fatal(ch, err)
	}
	if del, err := c.DeleteCert(ctx, "u1", "a.uz_le1"); err != nil || !del {
		t.Fatal(del, err)
	}
	a, _ = got.Load("cert.install")
	// the agent refuses unknown fields: exactly these, the chain as "" when there is none
	if m := a.(map[string]any); len(m) != 5 || m["cert"] != "C" || m["chain"] != "" || m["key"] != "K" {
		t.Fatalf("%v", a)
	}
}

// The agent refuses unknown fields, so each helper must send exactly what its operation
// takes (agent/src/mail.rs, ftp.rs, db.rs).
func TestServiceHelpersSendTheOperationsFields(t *testing.T) {
	var got sync.Map
	f := startFake(t, func(op string, args map[string]any) (any, *Error) {
		got.Store(op, args)
		switch op {
		case "mail.dkim":
			return map[string]any{"selector": "dkim", "txt": "v=DKIM1; p=X"}, nil
		case "db.release":
			return map[string]any{"mysql_users": []string{"u1_a"}, "killed": 2, "governor": true}, nil
		case "db.sizes":
			return map[string]any{"u1_a": 4096}, nil
		case "db.session.sweep":
			return map[string]any{"dropped": []string{"u1_S00000001ABCD"}}, nil
		}
		return map[string]any{}, nil
	})
	c := &Client{Socket: f.path}
	defer c.Close()
	ctx := context.Background()
	keys := func(op string) string {
		a, ok := got.Load(op)
		if !ok {
			return "not called"
		}
		var k []string
		for key := range a.(map[string]any) {
			k = append(k, key)
		}
		sort.Strings(k)
		return strings.Join(k, ",")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.SetMailDomain(ctx, MailDomain{Account: "u1", Name: "x.uz", Catchall: "/dev/null"}))
	must(c.RemoveMailDomain(ctx, "u1", "x.uz"))
	must(c.SetMailbox(ctx, Mailbox{Account: "u1", Address: "a@x.uz", Hash: "{CRAM-MD5}00", Keep: true}))
	must(c.RemoveMailbox(ctx, "u1", "a@x.uz"))
	d, err := c.MailDKIM(ctx, "x.uz", 2048)
	must(err)
	must(c.SetFTPUser(ctx, FTPUser{Account: "u1", Name: "ft1", Hash: "$6$x", Home: "/"}))
	must(c.RemoveFTPUser(ctx, "u1", "ft1"))
	must(c.CreateDB(ctx, "u1", "u1_a", ""))
	must(c.DropDB(ctx, "u1", "u1_a"))
	must(c.SetDBUser(ctx, "u1", "u1_a", "", nil))
	must(c.DropDBUser(ctx, "u1", "u1_a"))
	must(c.SuspendDBs(ctx, "u1", true))
	rel, err := c.ReleaseDBs(ctx, "u1")
	must(err)
	sizes, err := c.DBSizes(ctx, "u1")
	must(err)
	must(c.OpenDBSession(ctx, "u1", "u1_S00000001ABCD", "*00", "u1_a"))
	swept, err := c.SweepDBSessions(ctx, time.Unix(2, 0))
	must(err)
	must(c.SetCron(ctx, "u1", nil, true, false))
	must(c.RemoveCron(ctx, "u1"))
	for op, want := range map[string]string{
		"mail.domain.set":    "account,catchall,name",
		"mail.domain.remove": "account,name",
		"mail.box.set":       "account,address,hash,keep,quota_mb",
		"mail.box.remove":    "account,address",
		"mail.dkim":          "bits,name",
		"ftp.user.set":       "account,hash,home,name",
		"ftp.user.remove":    "account,name",
		"db.create":          "account,name", // no charset: the agent's default
		"db.drop":            "account,name",
		"db.user.set":        "account,grant,name", // no hash: the password stays
		"db.user.drop":       "account,name",
		"db.suspend":         "account,suspended",
		"db.release":         "account",
		"db.sizes":           "account",
		"db.session.open":    "account,db,hash,name",
		"db.session.sweep":   "before",
		"cron.set":           "account,container,jobs,suspended",
		"cron.remove":        "account",
	} {
		if k := keys(op); k != want {
			t.Errorf("%s sent %s, want %s", op, k, want)
		}
	}
	if a, _ := got.Load("db.session.sweep"); a.(map[string]any)["before"] != float64(2) || len(swept) != 1 {
		t.Errorf("sweep %v %v", a, swept)
	}
	if d.Selector != "dkim" || rel.Killed != 2 || !rel.Governor || sizes["u1_a"] != 4096 {
		t.Errorf("%+v %+v %v", d, rel, sizes)
	}
	if a, _ := got.Load("cron.set"); a.(map[string]any)["jobs"] == nil {
		t.Error("jobs sent as null; the agent wants a list")
	}
	a, _ := got.Load("db.user.set")
	if g := a.(map[string]any)["grant"]; g == nil {
		t.Error("grant sent as null; the agent wants a list")
	}
}

// The file manager's helpers (agent/src/files.rs): exactly the fields each job takes.
func TestFileHelpersSendTheOperationsFields(t *testing.T) {
	var got sync.Map
	f := startFake(t, func(op string, args map[string]any) (any, *Error) {
		got.Store(op, args)
		switch op {
		case "file.list":
			return map[string]any{"items": []map[string]any{{"name": "www", "type": "dir", "size": 18, "mode": 0o755, "mtime": 7}}, "truncated": true}, nil
		case "file.delete":
			return map[string]any{"deleted": 2}, nil
		case "file.download", "file.upload":
			return map[string]any{"size": 42}, nil
		}
		return map[string]any{}, nil
	})
	c := &Client{Socket: f.path}
	defer c.Close()
	ctx := context.Background()
	items, trunc, err := c.ListFiles(ctx, "u1", "/")
	if err != nil || !trunc || len(items) != 1 || items[0] != (FileEntry{Name: "www", Type: "dir", Size: 18, Mode: 0o755, MTime: 7}) {
		t.Fatal(items, trunc, err)
	}
	n, err := c.DeleteFiles(ctx, "u1", []string{"/a", "/b"})
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	for _, err := range []error{c.MakeDir(ctx, "u1", "/d"), c.RenameFile(ctx, "u1", "/a", "/b"), c.CopyFile(ctx, "u1", "/a", "/c"),
		c.Chmod(ctx, "u1", "/a", 0o640), c.Zip(ctx, "u1", []string{"/a"}, "/a.zip"), c.Extract(ctx, "u1", "/a.zip", "/x")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if s, err := c.Download(ctx, "u1", "/a", "dl0123456789abcdef"); err != nil || s != 42 {
		t.Fatal(s, err)
	}
	if s, err := c.Upload(ctx, "u1", "/a", "up0123456789abcdef"); err != nil || s != 42 {
		t.Fatal(s, err)
	}
	for op, want := range map[string]string{
		"file.list": "account,path", "file.mkdir": "account,path", "file.rename": "account,from,to",
		"file.copy": "account,from,to", "file.chmod": "account,mode,path", "file.delete": "account,paths",
		"file.zip": "account,paths,to", "file.extract": "account,path,to",
		"file.download": "account,path,spool", "file.upload": "account,path,spool",
	} {
		a, ok := got.Load(op)
		if !ok {
			t.Errorf("%s not called", op)
			continue
		}
		var k []string
		for key := range a.(map[string]any) {
			k = append(k, key)
		}
		sort.Strings(k)
		if strings.Join(k, ",") != want {
			t.Errorf("%s sent %v, want %s", op, k, want)
		}
	}
	if a, _ := got.Load("file.chmod"); a.(map[string]any)["mode"] != float64(0o640) {
		t.Errorf("mode %v", a)
	}
}

func TestDNSHelpersSendTheOperationsFields(t *testing.T) {
	var got sync.Map
	f := startFake(t, func(op string, args map[string]any) (any, *Error) {
		got.Store(op, args)
		switch op {
		case "dns.zone.get":
			return map[string]any{"records": []map[string]any{{"id": 7, "name": "a.uz", "type": "A", "content": "203.0.113.7", "ttl": 300, "prio": 0}}}, nil
		case "dns.record.set":
			return map[string]any{"id": 71}, nil
		}
		return map[string]any{}, nil
	})
	c := &Client{Socket: f.path}
	defer c.Close()
	ctx := context.Background()
	recs, err := c.DNSZone(ctx, "a.uz")
	if err != nil || len(recs) != 1 || recs[0] != (DNSRecord{ID: 7, Name: "a.uz", Type: "A", Content: "203.0.113.7", TTL: 300}) {
		t.Fatal(recs, err)
	}
	if err := c.CreateDNSZone(ctx, "a.uz", "ns1.example.net", "hostmaster.a.uz", 2026121701,
		[]DNSRecord{{ID: 5, Name: "a.uz", Type: "A", Content: "203.0.113.7", TTL: 3600}}); err != nil {
		t.Fatal(err)
	}
	a, _ := got.Load("dns.zone.create")
	m := a.(map[string]any)
	if m["serial"] != float64(2026121701) || m["primary"] != "ns1.example.net" {
		t.Fatal(m)
	}
	if rec := m["records"].([]any)[0].(map[string]any); rec["id"] != nil {
		t.Fatal("an id sent with a new record", rec)
	}
	id, err := c.SetDNSRecord(ctx, "a.uz", 0, DNSRecord{Name: "www.a.uz", Type: "CNAME", Content: "a.uz", TTL: 3600})
	if err != nil || id != 71 {
		t.Fatal(id, err)
	}
	a, _ = got.Load("dns.record.set")
	if _, has := a.(map[string]any)["id"]; has {
		t.Fatal("a new record sent an id")
	}
	if _, err := c.SetDNSRecord(ctx, "a.uz", 71, DNSRecord{Name: "www.a.uz", Type: "A", Content: "203.0.113.8", TTL: 3600}); err != nil {
		t.Fatal(err)
	}
	a, _ = got.Load("dns.record.set")
	if a.(map[string]any)["id"] != float64(71) {
		t.Fatal(a)
	}
	if err := c.DeleteDNSRecord(ctx, "a.uz", 71); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveDNSZone(ctx, "a.uz"); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"dns.record.delete", "dns.zone.remove"} {
		if _, ok := got.Load(op); !ok {
			t.Error(op, "not sent")
		}
	}
}

func TestGuardUsage(t *testing.T) {
	f := startFake(t, func(op string, args map[string]any) (any, *Error) {
		if op != "guard.usage" || len(args["accounts"].([]any)) != 2 {
			return nil, &Error{Code: "invalid", Message: op}
		}
		return map[string]any{"clk_tck": 100, "missing": []string{"x"},
			"accounts": map[string]any{"u1": map[string]any{"procs": 2, "rss_kb": 4000, "ticks": 75, "read_bytes": 1, "write_bytes": 2}}}, nil
	})
	c := &Client{Socket: f.path}
	defer c.Close()
	u, err := c.GuardUsage(context.Background(), []string{"u1", "x"})
	if err != nil || u.ClockTicks != 100 || u.Accounts["u1"] != (GuardCounters{Procs: 2, RSSKB: 4000, Ticks: 75, ReadBytes: 1, WriteBytes: 2}) || u.Missing[0] != "x" {
		t.Fatal(u, err)
	}
}
