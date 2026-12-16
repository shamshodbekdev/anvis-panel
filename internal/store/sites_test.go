package store

import (
	"context"
	"errors"
	"testing"
)

func TestSiteWrites(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := Site{Name: "a.uz", Account: "u1", Docroot: "/var/www/u1/data/www/a.uz", Active: true, PHP: true,
		Aliases: []string{"www.a.uz", "a.uz"}, Options: map[string]string{"hsts": "off"}}
	if err := st.CreateSite(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, err := st.Site(ctx, "a.uz")
	if err != nil || got.Account != "u1" || len(got.Aliases) != 1 || got.Aliases[0] != "www.a.uz" || got.Options["hsts"] != "off" {
		t.Fatalf("%+v %v", got, err)
	}
	if s, _ := st.SiteFor(ctx, "www.a.uz"); s != "a.uz" {
		t.Fatal("alias owner", s)
	}
	if _, err := st.SiteFor(ctx, "none.uz"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if n, _ := st.CountSites(ctx, "u1"); n != 1 {
		t.Fatal(n)
	}

	var taken *NameTakenError
	for _, c := range []struct {
		site  Site
		name  string
		alias bool
	}{
		{Site{Name: "a.uz", Account: "u2"}, "a.uz", false},
		{Site{Name: "www.a.uz", Account: "u2"}, "www.a.uz", false},
		{Site{Name: "b.uz", Account: "u2", Aliases: []string{"www.a.uz"}}, "www.a.uz", true},
		{Site{Name: "b.uz", Account: "u2", Aliases: []string{"a.uz"}}, "a.uz", true},
	} {
		err := st.CreateSite(ctx, c.site)
		if !errors.As(err, &taken) || taken.Name != c.name || taken.Alias != c.alias {
			t.Errorf("%+v: %v", c.site, err)
		}
	}

	up, err := st.UpdateSite(ctx, "a.uz", func(s *Site) error {
		s.Active = false
		s.Aliases = []string{"www.a.uz", "shop.a.uz"}
		s.Options["hsts"] = "on"
		return nil
	})
	if err != nil || up.Active || len(up.Aliases) != 2 {
		t.Fatal(up, err)
	}
	if got, _ := st.Site(ctx, "a.uz"); got.Active || got.Options["hsts"] != "on" || len(got.Aliases) != 2 {
		t.Fatalf("%+v", got)
	}
	// an update cannot take another site's names
	_ = st.CreateSite(ctx, Site{Name: "b.uz", Account: "u2"})
	if _, err := st.UpdateSite(ctx, "a.uz", func(s *Site) error { s.Aliases = []string{"b.uz"}; return nil }); !errors.As(err, &taken) {
		t.Fatal(err)
	}
	if _, err := st.UpdateSite(ctx, "none.uz", func(*Site) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}

	if ok, err := st.DeleteSite(ctx, "a.uz"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, _ := st.DeleteSite(ctx, "a.uz"); ok {
		t.Fatal("deleted twice")
	}
	// the aliases went with it: the name is free again
	if err := st.CreateSite(ctx, Site{Name: "c.uz", Account: "u1", Aliases: []string{"www.a.uz"}}); err != nil {
		t.Fatal(err)
	}

	c := Certificate{Account: "u1", Name: "c.uz", Kind: "ssl_selfsigned", Names: "c.uz", NotAfter: "2027-12-16"}
	if err := st.PutCertificate(ctx, c); err != nil {
		t.Fatal(err)
	}
	c.NotAfter = "2028-01-01"
	_ = st.PutCertificate(ctx, c)
	if l, _ := st.Certificates(ctx, "u1"); len(l) != 1 || l[0].NotAfter != "2028-01-01" {
		t.Fatalf("%+v", l)
	}
}
