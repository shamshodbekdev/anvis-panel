package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestCertOrderLifecycle(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	o := CertOrder{Account: "u1", Name: "a.uz_le1", Site: "a.uz", Names: "a.uz www.a.uz", Email: "w@a.uz", KeyLen: 2048}
	if err := st.StartCertOrder(ctx, o); err != nil {
		t.Fatal(err)
	}
	if err := st.StartCertOrder(ctx, o); !errors.Is(err, ErrExists) {
		t.Fatal("a pending order was started twice:", err)
	}
	certs, _ := st.Certificates(ctx, "u1")
	if len(certs) != 1 || certs[0].LEState != "processing" || !certs[0].LetsEncrypt || certs[0].Kind != "ssl_selfsigned" {
		t.Fatalf("%+v", certs)
	}
	now := time.Now()
	due, _ := st.DueCertOrders(ctx, now, 10)
	if len(due) != 1 || due[0].Names != "a.uz www.a.uz" || due[0].Site != "a.uz" || time.Since(due[0].Started) > time.Minute {
		t.Fatalf("%+v", due)
	}
	// not resolving here yet: wait without counting an attempt
	if err := st.RetryCertOrder(ctx, due[0], now.Add(time.Hour), false, "not pointed here"); err != nil {
		t.Fatal(err)
	}
	if due, _ := st.DueCertOrders(ctx, now, 10); len(due) != 0 {
		t.Fatal("retried order due at once")
	}
	if due, _ := st.DueCertOrders(ctx, now.Add(2*time.Hour), 10); len(due) != 1 || due[0].Attempts != 0 || due[0].Error != "not pointed here" {
		t.Fatalf("%+v", due)
	}
	end := now.AddDate(0, 0, 90)
	if err := st.FinishCertOrder(ctx, o, "a.uz www.a.uz", end); err != nil {
		t.Fatal(err)
	}
	certs, _ = st.Certificates(ctx, "u1")
	if certs[0].Kind != "ssl_existing" || certs[0].LEState != "issued" || certs[0].NotAfter != end.UTC().Format("2006-01-02") {
		t.Fatalf("%+v", certs[0])
	}
	got, _ := st.CertOrder(ctx, "u1", "a.uz_le1")
	if got.State != "issued" || got.Attempts != 1 {
		t.Fatalf("%+v", got)
	}

	// renewal: due 30 days before the end
	if r, _ := st.RenewableCertificates(ctx, now.AddDate(0, 0, 30), now); len(r) != 0 {
		t.Fatal("renewed too early")
	}
	r, _ := st.RenewableCertificates(ctx, now.AddDate(0, 0, 100), now)
	if len(r) != 1 {
		t.Fatal("not renewable")
	}
	if err := st.StartCertOrder(ctx, o); err != nil {
		t.Fatal(err)
	}
	certs, _ = st.Certificates(ctx, "u1")
	if certs[0].Kind != "ssl_existing" || certs[0].LEState != "issued" {
		t.Fatalf("a renewal must keep the certificate in use: %+v", certs[0])
	}
	if r, _ := st.RenewableCertificates(ctx, now.AddDate(0, 0, 100), now); len(r) != 0 {
		t.Fatal("renewal ordered twice")
	}
	// a failed renewal keeps the issued certificate and is not repeated at once
	if err := st.FailCertOrder(ctx, o, true, "rate limited"); err != nil {
		t.Fatal(err)
	}
	certs, _ = st.Certificates(ctx, "u1")
	if certs[0].LEState != "issued" {
		t.Fatalf("%+v", certs[0])
	}
	if r, _ := st.RenewableCertificates(ctx, now.AddDate(0, 0, 100), now.Add(-time.Hour)); len(r) != 0 {
		t.Fatal("failed renewal repeated at once")
	}
	if r, _ := st.RenewableCertificates(ctx, now.AddDate(0, 0, 100), now.Add(time.Hour)); len(r) != 1 {
		t.Fatal("failed renewal never repeated")
	}

	// a first order that fails shows the certificate as failed
	o2 := CertOrder{Account: "u1", Name: "b.uz_le1", Names: "b.uz", KeyLen: 2048}
	_ = st.StartCertOrder(ctx, o2)
	_ = st.FailCertOrder(ctx, o2, true, "unauthorized")
	certs, _ = st.Certificates(ctx, "u1")
	if certs[1].Name != "b.uz_le1" || certs[1].LEState != "failed" {
		t.Fatalf("%+v", certs[1])
	}
	if err := st.StartCertOrder(ctx, o2); err != nil {
		t.Fatal("a failed order cannot be retried:", err)
	}
}
