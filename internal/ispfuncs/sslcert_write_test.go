package ispfuncs

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/url"
	"testing"
	"time"
)

func testCertPEM(t *testing.T, names ...string) (string, string) {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(1),
		Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
		NotBefore: time.Now(), NotAfter: time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)},
		&x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: names[0]}}, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	kd, _ := x509.MarshalPKCS8PrivateKey(k)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}))
}

// What the mobile panel's upload does: sslcert.setcrt, then the certificate on a site.
func TestUploadCertificate(t *testing.T) {
	e := newWriteEnv(t)
	crt, key := testCertPEM(t, "c.uz", "www.c.uz")
	v := url.Values{"su": {"uxs1"}, "sok": {"ok"}, "crtname": {"c.uz_own"}, "crt": {crt}, "key": {key}, "cacrt": {""}}
	if d := e.call(t, admin(), "sslcert.setcrt", v); d.Error != nil {
		t.Fatal(errOf(d), errText(d))
	}
	certs, _ := e.st.Certificates(context.Background(), "uxs1")
	var got string
	for _, c := range certs {
		if c.Name == "c.uz_own" {
			got = c.Kind + " " + c.Names + " " + c.NotAfter
		}
	}
	if got != "ssl_existing c.uz www.c.uz 2027-06-01" {
		t.Fatalf("record %q", got)
	}
	if e.agent.certs["uxs1/c.uz_own"] == nil {
		t.Error("not installed")
	}
	// it is offered and usable on the site
	if d := e.call(t, admin(), "webdomain.edit", url.Values{"su": {"uxs1"}, "sok": {"ok"}, "elid": {"c.uz"},
		"secure": {"on"}, "ssl_cert": {"c.uz_own"}}); d.Error != nil || e.mustSite(t, "c.uz").Cert != "c.uz_own" {
		t.Fatal(errOf(d))
	}

	for _, tc := range []struct {
		why  string
		set  map[string]string
		want string
	}{
		{"name taken", nil, "exists/crtname"},
		{"bad name", map[string]string{"crtname": "a/b"}, "value/crtname"},
		{"not a certificate", map[string]string{"crtname": "x1", "crt": "hello"}, "value/crt"},
		{"key refused by the node", map[string]string{"crtname": "x2"}, "value/key"},
	} {
		v := url.Values{"su": {"uxs1"}, "sok": {"ok"}, "crtname": {"c.uz_own"}, "crt": {crt}, "key": {key}}
		for k, x := range tc.set {
			v.Set(k, x)
		}
		if tc.why == "key refused by the node" {
			e.agent.failNext = "cert.install:invalid"
		}
		if d := e.call(t, admin(), "sslcert.setcrt", v); errOf(d) != tc.want {
			t.Errorf("%s: %s want %s", tc.why, errOf(d), tc.want)
		}
	}
	if certs2, _ := e.st.Certificates(context.Background(), "uxs1"); len(certs2) != len(certs) {
		t.Error("a refused upload left a record")
	}
}

func TestDeleteCertificate(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	del := func(elid string) doc {
		return e.call(t, admin(), "sslcert.delete", url.Values{"su": {"uxs1"}, "elid": {elid}})
	}
	// a.uz serves a.uz_le2
	if d := del("a.uz_le1, a.uz_le2"); errOf(d) != "error/sslcert" {
		t.Fatalf("in use: %s", errOf(d))
	}
	if n, _ := e.st.Certificates(ctx, "uxs1"); len(n) != 4 {
		t.Fatal("all or nothing: a certificate went with a refused group")
	}
	_ = e.st.StartCertOrder(ctx, storeOrder("uxs1", "a.uz_le1"))
	if d := del("a.uz_le1"); d.Error != nil {
		t.Fatal(errOf(d))
	}
	certs, _ := e.st.Certificates(ctx, "uxs1")
	for _, c := range certs {
		if c.Name == "a.uz_le1" {
			t.Error("record kept")
		}
	}
	if _, err := e.st.CertOrder(ctx, "uxs1", "a.uz_le1"); err == nil {
		t.Error("order kept: the worker would issue a deleted certificate")
	}
	if e.agent.callCount("cert.delete") != 1 {
		t.Error("files not removed")
	}
	if d := del("nosuch"); d.Error != nil {
		t.Error("unknown:", errOf(d))
	}
	// another account's certificate is not found, not deleted
	if d := e.call(t, admin(), "sslcert.delete", url.Values{"su": {"custom"}, "elid": {"c.uz"}}); d.Error != nil {
		t.Error(errOf(d))
	}
	if certs, _ := e.st.Certificates(ctx, "uxs1"); len(certs) != 3 {
		t.Errorf("%d", len(certs))
	}
}
