package ispfuncs

import (
	"context"
	"crypto/rand"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/qr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
	"github.com/shamshodbekdev/anvis-panel/internal/totp"
)

// RecoveryCodes is how many single-use recovery codes enabling two-factor sign-in
// gives out (for a lost phone).
const RecoveryCodes = 10

func (a *Auth) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Auth) issuer() string {
	if a.Issuer != "" {
		return a.Issuer
	}
	return "AnvisPanel"
}

func errTOTP(msg string) error {
	return &ispmgr.Error{Type: ispmgr.TypeAuth, Object: "totp", Msg: msg}
}

// secondFactor checks the code of a password sign-in when name has two-factor sign-in
// on: a six-digit code of the current period (each once), or a recovery code (spent).
// No code: the answer says one is needed (auth/totp), and nothing counts as a failure.
func (a *Auth) secondFactor(ctx context.Context, name, code string) error {
	on, err := a.Store.TOTPEnabled(ctx, name)
	if err != nil {
		return err
	}
	if !on {
		return nil
	}
	if strings.TrimSpace(code) == "" {
		return errTOTP("Enter the code from your authenticator app")
	}
	ok, err := a.checkCode(ctx, name, code)
	if err != nil {
		return err
	}
	if !ok {
		a.failed(ispmgr.ClientIP(ctx), name, "totp")
		return errTOTP("Wrong or already used code")
	}
	return nil
}

// checkCode spends a code of name's secret in force, or one of its recovery codes.
func (a *Auth) checkCode(ctx context.Context, name, code string) (bool, error) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) > 64 {
		return false, nil
	}
	if len(code) != totp.Digits {
		return a.Store.UseRecoveryCode(ctx, name, code)
	}
	t, err := a.Store.TOTPOf(ctx, name)
	if err != nil {
		return false, err
	}
	key, err := totp.Decode(t.Secret)
	if err != nil {
		return false, err
	}
	step, ok := totp.Verify(key, code, a.now())
	if !ok {
		return false, nil
	}
	return a.Store.UseTOTPStep(ctx, name, step)
}

func (a *Auth) registerTwoFactor(srv *ispmgr.Server) {
	srv.Handle("totp", a.totpStatus)
	srv.Handle("totp.setup", a.totpSetup)
	srv.Handle("totp.enable", a.totpEnable)
	srv.Handle("totp.disable", a.totpDisable)
}

func (a *Auth) audit(ctx context.Context, c *ispmgr.Call, action string, err error) {
	e := store.AuditEntry{Actor: c.Caller.Name, IP: ispmgr.ClientIP(ctx), Action: action, Target: c.Acting.Name}
	if c.Acting.Name != c.Caller.Name {
		e.Actor += " as " + c.Acting.Name
	}
	if err != nil {
		e.Result = err.Error()
	}
	_ = a.Store.Audit(ctx, e)
}

// totpStatus: whether the acting name signs in with a second factor.
func (a *Auth) totpStatus(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	t, err := a.Store.TOTPOf(ctx, c.Acting.Name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return ispmgr.Form("totp", ispmgr.Field{Key: "enabled", Val: onOff(t.Enabled)},
		ispmgr.Field{Key: "recovery", Val: s(strconv.Itoa(t.Recovery))}), nil
}

// own refuses changing another's second factor: only its owner holds the phone.
func own(c *ispmgr.Call, fn string) error {
	if c.Acting.Name != c.Caller.Name {
		return ispmgr.ErrAccess(fn)
	}
	return nil
}

// totpSetup makes a new secret, pending until totp.enable proves it, and answers it
// with its otpauth:// address and that address's QR code: rows of 0 and 1.
func (a *Auth) totpSetup(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if err := own(c, "totp.setup"); err != nil {
		return nil, err
	}
	secret := totp.NewSecret()
	if err := a.Store.SetPendingTOTP(ctx, c.Caller.Name, secret); err != nil {
		if errors.Is(err, store.ErrExists) {
			return nil, &ispmgr.Error{Type: ispmgr.TypeExists, Object: "totp", Msg: "Two-factor sign-in is on already: turn it off first"}
		}
		return nil, err
	}
	uri := totp.URI(a.issuer(), c.Caller.Name, secret)
	code, err := qr.Encode([]byte(uri))
	if err != nil {
		return nil, err
	}
	rows := make([]string, code.Size)
	for y, row := range code.Modules {
		b := make([]byte, code.Size)
		for x, dark := range row {
			b[x] = '0'
			if dark {
				b[x] = '1'
			}
		}
		rows[y] = string(b)
	}
	return ispmgr.Form("totp.setup", ispmgr.Field{Key: "secret", Val: s(secret)}, ispmgr.Field{Key: "uri", Val: s(uri)},
		ispmgr.Field{Key: "qr", Val: s(strings.Join(rows, "\n"))}), nil
}

// newRecoveryCode is 40 random bits as XXXX-XXXX in the base32 alphabet.
func newRecoveryCode() string {
	const abc = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	out := make([]byte, 0, 9)
	for i, v := range b {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, abc[v&31])
	}
	return string(out)
}

// totpEnable puts the pending secret in force once a code of it is right, and answers
// the recovery codes: the only time they are shown.
func (a *Auth) totpEnable(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if err := own(c, "totp.enable"); err != nil {
		return nil, err
	}
	t, err := a.Store.TOTPOf(ctx, c.Caller.Name)
	if errors.Is(err, store.ErrNotFound) || (err == nil && t.Enabled) {
		return nil, ispmgr.ErrValueAs("totp", "Two-factor sign-in", "", "Start the setup again")
	}
	if err != nil {
		return nil, err
	}
	key, err := totp.Decode(t.Secret)
	if err != nil {
		return nil, err
	}
	step, ok := totp.Verify(key, c.Req.Get("code"), a.now())
	if !ok {
		return nil, ispmgr.ErrValueAs("code", "Code", "", "The six digits your app shows now")
	}
	codes := make([]string, RecoveryCodes)
	for i := range codes {
		codes[i] = newRecoveryCode()
	}
	err = a.Store.EnableTOTP(ctx, c.Caller.Name, step, codes)
	a.audit(ctx, c, "totp.enable", err)
	if err != nil {
		return nil, err
	}
	return ispmgr.Done("totp.enable").Set("recovery", s(strings.Join(codes, " "))), nil
}

// totpDisable turns the second factor off: its owner with a current or recovery code;
// staff or a reseller acting for an account (support for a lost phone) without one.
func (a *Auth) totpDisable(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if c.Acting.Name == c.Caller.Name {
		on, err := a.Store.TOTPEnabled(ctx, c.Caller.Name)
		if err != nil {
			return nil, err
		}
		if on {
			ok, err := a.checkCode(ctx, c.Caller.Name, c.Req.Get("code"))
			if err != nil {
				return nil, err
			}
			if !ok {
				a.failed(ispmgr.ClientIP(ctx), c.Caller.Name, "totp")
				return nil, ispmgr.ErrValueAs("code", "Code", "", "A current code or a recovery code")
			}
		}
	}
	err := a.Store.DeleteTOTP(ctx, c.Acting.Name)
	a.audit(ctx, c, "totp.disable", err)
	if err != nil {
		return nil, err
	}
	return ispmgr.Done("totp.disable"), nil
}
