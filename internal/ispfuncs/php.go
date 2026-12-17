package ispfuncs

import (
	"context"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// PHP is one installed PHP build.
type PHP struct {
	Short  string // "7.4"
	Full   string // "7.4.33"
	Flavor string // "alt" (CloudLinux alt-php), "remi", "native"
	Binary string // /opt/alt/php74/usr/bin/php
}

// Label is the version as the panel shows it: "7.4.33 (alt)".
func (p PHP) Label() string { return p.Full + " (" + p.Flavor + ")" }

// PHPInventory knows the installed PHP builds.
type PHPInventory struct {
	byShort map[string]PHP
	list    []PHP
}

// NewPHPInventory makes an inventory from a fixed list (tests, configuration). The system's
// own PHP (Flavor "native") is known by the name "native", as the previous panel stored it
// for sites on PHP-FPM, and is not one of the versions offered for a site.
func NewPHPInventory(list ...PHP) *PHPInventory {
	inv := &PHPInventory{byShort: map[string]PHP{}}
	for _, p := range list {
		if p.Flavor == "native" {
			p.Short = "native"
			inv.byShort["native"] = p
			continue
		}
		inv.byShort[p.Short] = p
		inv.list = append(inv.list, p)
	}
	sort.Slice(inv.list, func(i, j int) bool { return versionLess(inv.list[i].Short, inv.list[j].Short) })
	return inv
}

// DiscoverPHP finds the builds under /opt/alt/phpXY and /opt/remi/phpXY whose binary runs,
// and the system's own /usr/bin/php.
func DiscoverPHP(ctx context.Context) *PHPInventory {
	var found []PHP
	for _, flavor := range []struct{ glob, bin, name string }{
		{"/opt/alt/php[0-9]*", "usr/bin/php", "alt"},
		{"/opt/remi/php[0-9]*", "root/usr/bin/php", "remi"},
	} {
		dirs, _ := filepath.Glob(flavor.glob)
		for _, d := range dirs {
			bin := filepath.Join(d, flavor.bin)
			full := phpVersion(ctx, bin)
			if full == "" {
				continue
			}
			parts := strings.SplitN(full, ".", 3)
			if len(parts) < 2 {
				continue
			}
			found = append(found, PHP{Short: parts[0] + "." + parts[1], Full: full, Flavor: flavor.name, Binary: bin})
		}
	}
	if full := phpVersion(ctx, "/usr/bin/php"); full != "" {
		found = append(found, PHP{Short: "native", Full: full, Flavor: "native", Binary: "/usr/bin/php"})
	}
	return NewPHPInventory(found...)
}

func phpVersion(ctx context.Context, bin string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "-n", "-r", "echo PHP_VERSION;").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Get returns the build of a short version ("7.4").
func (inv *PHPInventory) Get(short string) (PHP, bool) {
	p, ok := inv.byShort[short]
	return p, ok
}

// List returns every build a site can choose, oldest first (not the system's own).
func (inv *PHPInventory) List() []PHP { return inv.list }

func versionLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] != pb[i] {
			return atoi(pa[i]) < atoi(pb[i])
		}
	}
	return len(pa) < len(pb)
}
