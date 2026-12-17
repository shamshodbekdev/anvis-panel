package store

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestBranding(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	if _, err := st.BrandOf(ctx, ""); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := st.SetBrand(ctx, Brand{Owner: "", Name: "Host", Color: "#4f46e5"}); err != nil {
		t.Fatal(err)
	}
	logo := []byte("\x89PNG...")
	if err := st.SetBrand(ctx, Brand{Owner: "r1", Name: "R One", Domain: "panel.r1.uz", Logo: logo, LogoType: "image/png", Updated: 5}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetBrand(ctx, Brand{Owner: "r2", Domain: "panel.r1.uz"}); !errors.Is(err, ErrExists) {
		t.Fatal("one domain for two resellers", err)
	}
	if err := st.SetBrand(ctx, Brand{Owner: "r2", Name: "R Two"}); err != nil {
		t.Fatal("two brands without a domain", err)
	}
	b, err := st.BrandByDomain(ctx, "panel.r1.uz")
	if err != nil || b.Owner != "r1" || !bytes.Equal(b.Logo, logo) || b.Updated != 5 {
		t.Fatal(b, err)
	}
	if _, err := st.BrandByDomain(ctx, ""); !errors.Is(err, ErrNotFound) {
		t.Fatal("the empty domain matched", err)
	}
	if err := st.SetBrand(ctx, Brand{Owner: "r1", Name: "R1"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := st.BrandOf(ctx, "r1"); b.Name != "R1" || b.Logo != nil || b.Domain != "" {
		t.Fatal("replace", b)
	}
	if err := st.DeleteBrand(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.BrandOf(ctx, "r1"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}
