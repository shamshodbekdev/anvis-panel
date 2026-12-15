package ispmgr

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// MaxBodyBytes caps a request body. Forms are small; uploads use their own endpoint.
const MaxBodyBytes = 1 << 20

// reserved parameters: protocol machinery, not function parameters
var reserved = map[string]bool{
	"func": true, "out": true, "authinfo": true, "auth": true, "su": true,
	"elid": true, "plid": true, "sok": true, "lang": true,
}

// secret parameters are never logged or echoed back
var secret = map[string]bool{
	"authinfo": true, "auth": true, "passwd": true, "confirm": true, "password": true,
	"key": true, "passwd_confirm": true, "new_password": true, "old_password": true,
}

// Request is one parsed call.
type Request struct {
	Func     string
	Out      string // "json" (the only output the clients use)
	User     string // from authinfo
	Password string // from authinfo
	Session  string // auth=<session id>
	SU       string // act as this account
	ElID     string // the element the function works on
	PlID     string // parent element (nested lists)
	Submit   bool   // sok=ok: submit the form instead of reading it
	Params   url.Values
}

var (
	funcName = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)*$`)
	// account names: what the platform creates (uxs…), resellers and staff logins
	accountName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.@-]{0,63}$`)
)

// ValidAccount reports whether s can be an account name.
func ValidAccount(s string) bool { return accountName.MatchString(s) }

// ParseRequest reads a call from GET query or POST form (the body wins over the query).
func ParseRequest(w http.ResponseWriter, r *http.Request) (*Request, *Error) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		return nil, &Error{Type: TypeValue, Object: "method", Value: r.Method, Msg: "Use GET or POST"}
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	if err := r.ParseForm(); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return nil, &Error{Type: TypeValue, Object: "body", Msg: "Request is too large"}
		}
		return nil, &Error{Type: TypeValue, Object: "body", Msg: "Malformed request"}
	}
	f := r.Form

	req := &Request{
		Func:    strings.TrimSpace(f.Get("func")),
		Out:     strings.TrimSpace(f.Get("out")),
		Session: f.Get("auth"),
		SU:      strings.TrimSpace(f.Get("su")),
		ElID:    f.Get("elid"),
		PlID:    f.Get("plid"),
		Submit:  f.Get("sok") == "ok",
		Params:  url.Values{},
	}
	if req.Func == "" {
		req.Func = "dashboard" // what the panel opens without a function
	}
	if !funcName.MatchString(req.Func) {
		return nil, ErrValue("func", req.Func, "")
	}
	if req.Out != "" && req.Out != "json" {
		return nil, ErrValue("out", req.Out, "Only out=json is supported")
	}
	if req.SU != "" && !ValidAccount(req.SU) {
		return nil, ErrValue("su", req.SU, "")
	}
	if ai := f.Get("authinfo"); ai != "" {
		// the password may contain ':' — split on the first one only
		user, pass, ok := strings.Cut(ai, ":")
		if !ok || !ValidAccount(user) || pass == "" {
			return nil, ErrAuth()
		}
		req.User, req.Password = user, pass
	}
	for k, vs := range f {
		if !reserved[k] {
			req.Params[k] = vs
		}
	}
	return req, nil
}

// Get returns a function parameter.
func (r *Request) Get(key string) string { return r.Params.Get(key) }

// Redacted returns the parameters safe to log: secrets replaced.
func (r *Request) Redacted() map[string]string {
	out := make(map[string]string, len(r.Params)+2)
	for k := range r.Params {
		if secret[k] {
			out[k] = "***"
		} else {
			out[k] = r.Params.Get(k)
		}
	}
	if r.ElID != "" {
		out["elid"] = r.ElID
	}
	if r.SU != "" {
		out["su"] = r.SU
	}
	return out
}
