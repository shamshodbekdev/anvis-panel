package ispmgr

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Access levels, as the platform's clients know them.
const (
	LevelUser     = 16
	LevelReseller = 24
	LevelAdmin    = 30 // the live panel reports root and staff at level 30
)

// Principal is an authenticated identity.
type Principal struct {
	Name  string
	Level int
	Owner string // the reseller a user belongs to ("" = the provider)
}

// Call is what a function handler gets.
type Call struct {
	Req *Request
	// Caller is who authenticated; Acting is whom the call is for: Caller itself, or
	// the account named by su= when the caller may act as it.
	Caller Principal
	Acting Principal
}

// Handler implements one function.
type Handler func(ctx context.Context, c *Call) (*Doc, error)

// Auth checks credentials and delegation. Implementations must take the same time
// for an unknown user as for a wrong password.
type Auth interface {
	// Password authenticates authinfo=user:password.
	Password(ctx context.Context, user, password string) (Principal, error)
	// Session resolves auth=<session id>.
	Session(ctx context.Context, id string) (Principal, error)
	// Account returns the principal of an account (for su=).
	Account(ctx context.Context, name string) (Principal, error)
}

// Server serves /ispmgr.
type Server struct {
	auth     Auth
	log      *slog.Logger
	handlers map[string]Handler
	public   map[string]bool // functions callable without credentials (auth key login)
	// TrustedProxies are the reverse proxies whose X-Real-IP is believed (default:
	// loopback only).
	TrustedProxies []netip.Prefix
}

// NewServer makes a server with no functions registered.
func NewServer(auth Auth, log *slog.Logger) *Server {
	return &Server{auth: auth, log: log, handlers: map[string]Handler{}, public: map[string]bool{},
		TrustedProxies: LoopbackProxies}
}

// Handle registers fn.
func (s *Server) Handle(fn string, h Handler) { s.handlers[fn] = h }

// Wrap puts mw around the handler of fn (registered before); false when there is none.
func (s *Server) Wrap(fn string, mw func(Handler) Handler) bool {
	h, ok := s.handlers[fn]
	if ok {
		s.handlers[fn] = mw(h)
	}
	return ok
}

// HandlePublic registers fn as callable without credentials. Only for functions that
// authenticate by their own parameters (the one-time key of func=auth).
func (s *Server) HandlePublic(fn string, h Handler) {
	s.handlers[fn] = h
	s.public[fn] = true
}

// Functions lists the registered functions (for diagnostics and the compat report).
func (s *Server) Functions() []string {
	out := make([]string, 0, len(s.handlers))
	for fn := range s.handlers {
		out = append(out, fn)
	}
	sort.Strings(out)
	return out
}

// CanActAs reports whether caller may act as target: admins as anyone, resellers as
// themselves and their own clients, users only as themselves.
func CanActAs(caller, target Principal) bool {
	switch {
	case caller.Name == target.Name:
		return true
	case caller.Level >= LevelAdmin:
		return true
	case caller.Level >= LevelReseller:
		return target.Owner == caller.Name && target.Level < LevelReseller
	default:
		return false
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	req, perr := ParseRequest(w, r)
	if perr != nil {
		s.write(w, &Doc{Func: r.FormValue("func"), Err: perr})
		return
	}
	ip := clientIP(r, s.TrustedProxies)
	doc := s.dispatch(WithClientIP(r.Context(), ip), req)
	s.write(w, doc)

	attrs := []any{
		"func", req.Func, "user", req.User, "su", req.SU,
		"ms", time.Since(start).Milliseconds(), "ip", ip,
	}
	if doc.Err != nil {
		attrs = append(attrs, "error", doc.Err.Type, "object", doc.Err.Object)
		s.log.Info("ispmgr call failed", attrs...)
	} else {
		s.log.Debug("ispmgr call", attrs...)
	}
}

func (s *Server) dispatch(ctx context.Context, req *Request) *Doc {
	h, ok := s.handlers[req.Func]
	call := &Call{Req: req}

	// Authenticate before saying whether a function exists, so that the function list
	// cannot be probed anonymously. Only public functions skip this.
	if !ok || !s.public[req.Func] {
		caller, err := s.authenticate(ctx, req)
		if err != nil {
			return &Doc{Func: req.Func, Err: ErrAuth()}
		}
		if !ok {
			return &Doc{Func: req.Func, Err: ErrNoFunc(req.Func)}
		}
		call.Caller, call.Acting = caller, caller
		if req.SU != "" && req.SU != caller.Name {
			target, err := s.auth.Account(ctx, req.SU)
			if err != nil {
				// do not reveal whether the account exists to someone who may not see it
				if caller.Level >= LevelAdmin {
					return &Doc{Func: req.Func, Err: ErrMissed("users", req.SU)}
				}
				return &Doc{Func: req.Func, Err: ErrAccess("su")}
			}
			if !CanActAs(caller, target) {
				return &Doc{Func: req.Func, Err: ErrAccess("su")}
			}
			call.Acting = target
		}
	}

	doc, err := h(ctx, call)
	if err != nil {
		pe, known := AsError(err)
		if !known {
			s.log.Error("ispmgr handler failed", "func", req.Func, "su", req.SU,
				"params", req.Redacted(), "err", err)
		}
		return &Doc{Func: req.Func, Err: pe}
	}
	if doc == nil {
		doc = Done(req.Func)
	}
	if doc.Func == "" {
		doc.Func = req.Func
	}
	return doc
}

func (s *Server) authenticate(ctx context.Context, req *Request) (Principal, error) {
	if req.User != "" {
		return s.auth.Password(ctx, req.User, req.Password)
	}
	if req.Session != "" {
		return s.auth.Session(ctx, req.Session)
	}
	return Principal{}, ErrAuth()
}

func (s *Server) write(w http.ResponseWriter, doc *Doc) {
	if doc.File != nil {
		defer doc.File.Body.Close()
		if doc.Err == nil {
			h := w.Header()
			h.Set("Content-Type", "application/octet-stream")
			cd := mime.FormatMediaType("attachment", map[string]string{"filename": doc.File.Name})
			if cd == "" { // a name it cannot encode
				cd = "attachment"
			}
			h.Set("Content-Disposition", cd)
			h.Set("Content-Length", strconv.FormatInt(doc.File.Size, 10))
			h.Set("Cache-Control", "no-store")
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Content-Security-Policy", "sandbox")
			w.WriteHeader(http.StatusOK)
			_, _ = io.CopyN(w, doc.File.Body, doc.File.Size)
			return
		}
	}
	if doc.Err == nil && localPath(doc.Redirect) {
		h := w.Header()
		h.Set("Location", doc.Redirect)
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		w.WriteHeader(http.StatusSeeOther)
		return
	}
	body, err := json.Marshal(doc)
	if err != nil {
		s.log.Error("ispmgr encode failed", "func", doc.Func, "err", err)
		body, _ = json.Marshal(&Doc{Func: doc.Func, Err: errInternal})
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	// Errors travel inside the document with HTTP 200, as the protocol's clients expect:
	// they treat HTTP 5xx as "panel unavailable, retry" and 4xx as transport failures.
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// localPath reports whether p is a path on this site: "/x", never "//host" or "/\\host".
func localPath(p string) bool {
	return len(p) > 0 && p[0] == '/' && (len(p) == 1 || (p[1] != '/' && p[1] != '\\')) &&
		!strings.ContainsAny(p, "\r\n")
}
