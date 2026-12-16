package ispmgr

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func marshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

func TestScalarWrapping(t *testing.T) {
	cases := []struct {
		in   Scalar
		want string
	}{
		{S("uxs1a2b"), `{"$":"uxs1a2b"}`},
		{Scalar{}, `{}`},                                    // the live panel sends empty values as {}
		{Scalar{Text: "k", ID: "k"}, `{"$id":"k","$":"k"}`}, // a session (func=su)
		{L("Issued", "ssl_existing"), `{"$orig":"ssl_existing","$":"Issued"}`},
		{On(true), `{"$":"on"}`},
		{On(false), `{}`},
		{S(`a"b\c` + "\n"), `{"$":"a\"b\\c\n"}`},
		{S("Toshkent — ўзбек"), `{"$":"Toshkent — ўзбек"}`},
	}
	for _, c := range cases {
		if got := string(marshal(t, c.in)); got != c.want {
			t.Errorf("%#v: got %s want %s", c.in, got, c.want)
		}
	}
}

func userRows() []Elem {
	return []Elem{
		{
			{"name", S("uxs1a2b")}, {"owner", Scalar{}}, {"active", On(true)},
			{"quota_used", S("123.5")}, {"quota_total", S("1024")},
			{"limit_webdomains", S("1")}, {"limit_emails", S("5")}, {"limit_db", S("2")},
		},
		{
			{"name", S("uxs9z9z")}, {"owner", S("reseller1")}, {"active", Scalar{}},
			{"quota_used", Scalar{}}, {"quota_total", S("2048")},
			{"limit_webdomains", S("3")}, {"limit_emails", S("10")}, {"limit_db", S("4")},
		},
	}
}

func TestListDecodesInMobilePanel(t *testing.T) {
	body := marshal(t, List("user", userRows()))
	d := decodeMobile(t, body)
	if e := d.err(); e != nil {
		t.Fatalf("unexpected error %+v", e)
	}
	rows := d.Rows()
	want := []map[string]string{
		{"name": "uxs1a2b", "owner": "", "active": "on", "quota_used": "123.5", "quota_total": "1024",
			"limit_webdomains": "1", "limit_emails": "5", "limit_db": "2"},
		{"name": "uxs9z9z", "owner": "reseller1", "active": "", "quota_used": "", "quota_total": "2048",
			"limit_webdomains": "3", "limit_emails": "10", "limit_db": "4"},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows\n got %v\nwant %v", rows, want)
	}
}

func TestListDecodesInHostingService(t *testing.T) {
	doc := decodeHosting(t, marshal(t, List("user", userRows())))
	if doc["error"] != nil {
		t.Fatalf("unexpected error %v", doc["error"])
	}
	users := hostingListUsers(doc)
	if len(users) != 2 {
		t.Fatalf("got %d users", len(users))
	}
	if users[0]["name"] != "uxs1a2b" || users[1]["owner"] != "reseller1" {
		t.Fatalf("users %v", users)
	}
	// reseller_usage(): int(float(c.get(key) or 0)) — an empty value must be falsy (None)
	if users[1]["quota_used"] != nil {
		t.Fatalf("empty quota_used must decode to None, got %#v", users[1]["quota_used"])
	}
	// reseller_clients(): u.get("owner") == username
	var clients int
	for _, u := range users {
		if u["owner"] == "reseller1" {
			clients++
		}
	}
	if clients != 1 {
		t.Fatalf("reseller1 clients = %d", clients)
	}
}

func TestEmptyListIsAnArray(t *testing.T) {
	body := string(marshal(t, List("email", nil)))
	if !strings.Contains(body, `"elem":[]`) {
		t.Fatalf("empty list must send elem: [], got %s", body)
	}
	if rows := decodeMobile(t, []byte(body)).Rows(); len(rows) != 0 {
		t.Fatalf("rows %v", rows)
	}
	// hosting-service usage(): elems = doc.get("elem") or []; len(elems)
	if elems, _ := decodeHosting(t, []byte(body))["elem"].([]any); len(elems) != 0 {
		t.Fatalf("elem %v", elems)
	}
}

func TestLocalisedLabelKeepsOrig(t *testing.T) {
	rows := []Elem{{{"key", S("site.uz_le1")}, {"type", L("Existing", "ssl_existing")}}}
	got := decodeMobile(t, marshal(t, List("sslcert", rows))).Rows()[0]
	if got["type"] != "Existing" || got["type#orig"] != "ssl_existing" {
		t.Fatalf("row %v", got)
	}
	// hosting-service issued_certificate(): kind = elem.get("type"); kind.get("$orig")
	doc := decodeHosting(t, marshal(t, List("sslcert", rows)))
	elem := doc["elem"].([]any)[0].(map[string]any)
	if elem["type"].(map[string]any)["$orig"] != "ssl_existing" {
		t.Fatalf("elem %v", elem)
	}
}

func TestFormWithSelectList(t *testing.T) {
	d := Form("webdomain.edit",
		Field{"elid", S("site.uz")}, Field{"secure", On(true)}, Field{"ssl_cert", S("site.uz_le1")},
		Field{"redirect_http", Scalar{}},
	)
	d.SLists = []SList{{Name: "php_lsapi_version", Options: []Option{
		{"7.4", "PHP 7.4"}, {"8.2", "PHP 8.2"},
	}}}
	md := decodeMobile(t, marshal(t, d))
	if mobileFlatten(md["secure"]) != "on" || mobileFlatten(md["ssl_cert"]) != "site.uz_le1" {
		t.Fatalf("form fields %v", md)
	}
	if mobileFlatten(md["redirect_http"]) != "" {
		t.Fatal("empty field must flatten to empty")
	}
	opts := md.Options("php_lsapi_version")
	if !reflect.DeepEqual(opts, []mobileOption{{"7.4", "PHP 7.4"}, {"8.2", "PHP 8.2"}}) {
		t.Fatalf("options %v", opts)
	}
	// hosting-service site_certificate(): _value(doc.get("secure")) == "on"
	hd := decodeHosting(t, marshal(t, d))
	if hostingValue(hd["secure"]) != "on" || hostingValue(hd["ssl_cert"]) != "site.uz_le1" {
		t.Fatalf("hosting form %v", hd)
	}
}

func TestSetReplacesField(t *testing.T) {
	d := Form("x", Field{"a", S("1")})
	d.Set("a", S("2")).Set("b", S("3"))
	if len(d.Fields) != 2 || d.Fields[0].Val.Text != "2" || d.Fields[1].Key != "b" {
		t.Fatalf("fields %v", d.Fields)
	}
}

func TestDoneIsNotAnError(t *testing.T) {
	body := marshal(t, Done("user.edit"))
	if e := decodeMobile(t, body).err(); e != nil {
		t.Fatalf("mobile sees error %+v", e)
	}
	if decodeHosting(t, body)["error"] != nil {
		t.Fatal("hosting-service sees an error")
	}
}

func TestErrorDecodesInBothClients(t *testing.T) {
	body := marshal(t, &Doc{Func: "user.edit", Err: ErrExists("users", "uxs1a2b")})

	me := decodeMobile(t, body).err()
	if me == nil || me.Type != "exists" || me.Object != "users" || !strings.Contains(me.Message, "uxs1a2b") {
		t.Fatalf("mobile error %+v", me)
	}

	doc := decodeHosting(t, body)
	e, ok := doc["error"].(map[string]any)
	if !ok {
		t.Fatalf("hosting-service: no error in %s", body)
	}
	// ISPManagerError(message, code=error.get("$type"), obj=error.get("$object"))
	if e["$type"] != "exists" || e["$object"] != "users" {
		t.Fatalf("hosting error %v", e)
	}
	if msg := hostingErrorMessage(e); !strings.Contains(msg, "already exists") {
		t.Fatalf("message %q", msg)
	}
}

// The live panel's answer to an unknown function, captured from ISPmanager 6
// (testdata/live-error-missed-function.json). Ours must carry the same keys with the
// same values where the clients look.
func TestErrorShapeMatchesLivePanel(t *testing.T) {
	raw, err := os.ReadFile("testdata/live-error-missed-function.json")
	if err != nil {
		t.Fatal(err)
	}
	var live map[string]any
	if err := json.Unmarshal(raw, &live); err != nil {
		t.Fatal(err)
	}
	var ours map[string]any
	if err := json.Unmarshal(marshal(t, ErrNoFunc("anvis.nosuchfunc")), &ours); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"$type", "$object", "$lang"} {
		if ours[k] != live[k] {
			t.Errorf("%s: ours %v live %v", k, ours[k], live[k])
		}
	}
	if _, ok := ours["msg"].(map[string]any)["$"].(string); !ok {
		t.Error(`msg must be {"$": text}`)
	}
	if !reflect.DeepEqual(ours["param"], live["param"]) {
		t.Errorf("param\n ours %v\n live %v", ours["param"], live["param"])
	}
}

func TestAsErrorHidesInternalDetails(t *testing.T) {
	pe, known := AsError(os.ErrPermission)
	if known || pe.Type != TypeError || strings.Contains(pe.Msg, "permission") {
		t.Fatalf("internal error leaked: %+v", pe)
	}
	pe, known = AsError(ErrValue("name", "bad name", ""))
	if !known || pe.Object != "name" {
		t.Fatalf("protocol error lost: %+v", pe)
	}
}

// writeString must produce exactly what encoding/json produces, for every input.
func TestWriteStringMatchesEncodingJSON(t *testing.T) {
	cases := []string{"", "plain", `quote " and \ backslash`, "<b>&amp;</b>", "tab\tnl\nCR\r", "\x00\x01\x1f\x7f",
		"uzbek oʻzbek ünïcödé 日本語 🚀", "  ", "bad \xff utf8 \xc3", "/var/www/uxs1/data/www/a.uz"}
	for i := 0; i < 2000; i++ { // pseudo-random bytes
		b := make([]byte, i%40)
		for j := range b {
			b[j] = byte((i*131 + j*17) % 256)
		}
		cases = append(cases, string(b))
	}
	for _, c := range cases {
		var buf bytes.Buffer
		writeString(&buf, c)
		want, _ := json.Marshal(c)
		if buf.String() != string(want) {
			t.Fatalf("%q: got %s want %s", c, buf.String(), want)
		}
	}
}

func BenchmarkListDocument(b *testing.B) {
	rows := make([]Elem, 200)
	for i := range rows {
		rows[i] = Elem{{Key: "name", Val: S("site" + strconv.Itoa(i) + ".example.uz")}, {Key: "owner", Val: S("uxs1")},
			{Key: "docroot", Val: S("/var/www/uxs1/data/www/site.example.uz")}, {Key: "active", Val: On(true)},
			{Key: "php_version", Val: L("8.4.28 (alt)", "8.4")}}
	}
	d := List("webdomain", rows)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := d.MarshalJSON(); err != nil {
			b.Fatal(err)
		}
	}
}
