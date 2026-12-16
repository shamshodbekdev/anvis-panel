package ispmgr

import (
	"bytes"
	"errors"
	"fmt"
)

// Error types the protocol's clients act on.
const (
	TypeExists = "exists" // the element already exists (hosting-service treats it as done)
	TypeMissed = "missed" // unknown element or function
	TypeValue  = "value"  // a parameter is invalid; Object names it
	TypeAccess = "access" // the caller may not do this
	TypeAuth   = "auth"   // bad credentials or session
	TypeLimit  = "limit"  // a preset limit would be exceeded
	TypeError  = "error"  // anything else; details stay in the server log
)

// Error is a failed call. It encodes as the protocol's doc.error:
//
//	{"$type":"missed","$object":"users","$lang":"en","msg":{"$":"…"},
//	 "param":[{"$name":"object","$type":"msg","$":"users"},{"$name":"value","$":"uxs1"}]}
type Error struct {
	Type   string // TypeExists, TypeMissed, …
	Object string // what it is about: a field, a table, "function"
	Value  string // the offending value, if any
	Msg    string // human-readable text
}

func (e *Error) Error() string {
	if e.Object != "" {
		return fmt.Sprintf("%s(%s): %s", e.Type, e.Object, e.Msg)
	}
	return fmt.Sprintf("%s: %s", e.Type, e.Msg)
}

// MarshalJSON writes the doc.error object.
func (e *Error) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(`{"$type":`)
	writeString(&b, e.Type)
	b.WriteString(`,"$object":`)
	writeString(&b, e.Object)
	b.WriteString(`,"$lang":`)
	writeString(&b, Lang)
	b.WriteString(`,"msg":{"$":`)
	writeString(&b, e.Msg)
	b.WriteString(`},"param":[{"$name":"object","$type":"msg","$":`)
	writeString(&b, e.Object)
	b.WriteString(`},{"$name":"value","$":`)
	writeString(&b, e.Value)
	b.WriteString(`}]}`)
	return b.Bytes(), nil
}

// ErrExists: the element already exists.
func ErrExists(object, value string) *Error {
	return &Error{Type: TypeExists, Object: object, Value: value,
		Msg: fmt.Sprintf("%s '%s' already exists", object, value)}
}

// ErrMissed: no such element. object is the collection ("users", "webdomain", …),
// matching the live panel, which names the table.
func ErrMissed(object, value string) *Error {
	return &Error{Type: TypeMissed, Object: object, Value: value,
		Msg: fmt.Sprintf("%s with '%s' does not exist", object, value)}
}

// ErrExistsAs is ErrExists worded as the panel words it for a named kind of object:
// ErrExistsAs("user", "User", "uxs1") → "User with 'uxs1' already exists".
func ErrExistsAs(object, label, value string) *Error {
	return &Error{Type: TypeExists, Object: object, Value: value,
		Msg: fmt.Sprintf("%s with '%s' already exists", label, value)}
}

// ErrMissedAs is ErrMissed worded as the panel words it (two spaces and a trailing space
// included): ErrMissedAs("preset", "Template", "x") → "Template with  'x' does not exist ".
// An empty label gives the panel's answer for an unknown elid of a group action.
func ErrMissedAs(object, label, value string) *Error {
	return &Error{Type: TypeMissed, Object: object, Value: value,
		Msg: fmt.Sprintf("%s with  '%s' does not exist ", label, value)}
}

// ErrNoFunc: the function is not implemented.
func ErrNoFunc(name string) *Error {
	return &Error{Type: TypeMissed, Object: "function", Value: name,
		Msg: fmt.Sprintf("Failed to find the '%s' function", name)}
}

// ErrValue: parameter field has an invalid value.
func ErrValue(field, value, why string) *Error {
	msg := fmt.Sprintf("The '%s' field has invalid value.", field)
	if why != "" {
		msg += " " + why
	}
	return &Error{Type: TypeValue, Object: field, Value: value, Msg: msg}
}

// ErrValueAs is ErrValue worded as the panel words it, with the field's label and an
// optional description: "The 'Owner' field has invalid value. " (trailing space included).
func ErrValueAs(object, label, value, desc string) *Error {
	return &Error{Type: TypeValue, Object: object, Value: value,
		Msg: fmt.Sprintf("The '%s' field has invalid value. %s", label, desc)}
}

// ErrBadElid: the element a form was opened for does not exist (or is not the caller's).
// The panel answers this, not "missed", when a form gets an unknown elid.
func ErrBadElid(value string) *Error {
	return &Error{Type: TypeValue, Object: "elid", Value: value,
		Msg: "The 'Element identifier' field has invalid value. "}
}

// ErrAccess: the caller may not do this.
func ErrAccess(what string) *Error {
	return &Error{Type: TypeAccess, Object: what, Msg: "Access denied"}
}

// ErrAuth: bad credentials or session. The message never says which part was wrong.
func ErrAuth() *Error {
	return &Error{Type: TypeAuth, Object: "badpassword", Msg: "Invalid username or password"}
}

// ErrLimitAs is a limit error with the panel's own text.
func ErrLimitAs(limit, msg string) *Error {
	return &Error{Type: TypeLimit, Object: limit, Msg: msg}
}

// ErrLimit: a preset limit would be exceeded.
func ErrLimit(limit string) *Error {
	return &Error{Type: TypeLimit, Object: limit, Msg: fmt.Sprintf("The limit '%s' is exceeded", limit)}
}

// errInternal hides an unexpected failure from the caller; the cause is logged.
var errInternal = &Error{Type: TypeError, Object: "internal", Msg: "Internal error"}

// AsError returns err as a protocol error: protocol errors pass through, anything
// else becomes an opaque internal error (its text may contain paths or SQL).
func AsError(err error) (*Error, bool) {
	var pe *Error
	if errors.As(err, &pe) {
		return pe, true
	}
	return errInternal, false
}
