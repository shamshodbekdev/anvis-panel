// anvis-loadtest drives an AnvisPanel /ispmgr endpoint with concurrent keep-alive clients
// and reports throughput and latency percentiles.
//
//	ANVIS_AUTH=user:password anvis-loadtest -url http://127.0.0.1:1600 -c 100 -d 10s \
//	    -funcs user,preset,webdomain -su uxs1
//
// The credentials come from the environment so they never show in the process list.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func main() {
	target := flag.String("url", "http://127.0.0.1:1600", "panel base URL")
	conc := flag.Int("c", 50, "concurrent clients")
	dur := flag.Duration("d", 10*time.Second, "duration")
	funcs := flag.String("funcs", "user,preset,webdomain", "functions to call, round robin")
	su := flag.String("su", "", "act as this account (adds su=)")
	flag.Parse()
	auth := os.Getenv("ANVIS_AUTH")
	if auth == "" {
		fmt.Fprintln(os.Stderr, "ANVIS_AUTH=user:password is required")
		os.Exit(2)
	}
	fns := strings.Split(*funcs, ",")
	tr := &http.Transport{MaxIdleConns: *conc * 2, MaxIdleConnsPerHost: *conc * 2, IdleConnTimeout: time.Minute}
	client := &http.Client{Transport: tr, Timeout: 30 * time.Second}

	ctx, cancel := context.WithTimeout(context.Background(), *dur)
	defer cancel()
	var ok, failed, appErr atomic.Int64
	lat := make([][]time.Duration, *conc)
	var wg sync.WaitGroup
	start := time.Now()
	for w := 0; w < *conc; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := w; ctx.Err() == nil; i++ {
				form := url.Values{"func": {fns[i%len(fns)]}, "out": {"json"}, "authinfo": {auth}}
				if *su != "" {
					form.Set("su", *su)
				}
				t0 := time.Now()
				resp, err := client.PostForm(*target+"/ispmgr", form)
				if err != nil {
					if ctx.Err() == nil {
						failed.Add(1)
					}
					continue
				}
				body, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				d := time.Since(t0)
				if resp.StatusCode != 200 {
					failed.Add(1)
					continue
				}
				if strings.Contains(string(body[:min(len(body), 200)]), `"error"`) {
					appErr.Add(1)
				}
				ok.Add(1)
				lat[w] = append(lat[w], d)
			}
		}(w)
	}
	wg.Wait()
	elapsed := time.Since(start)
	var all []time.Duration
	for _, l := range lat {
		all = append(all, l...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
	p := func(q float64) time.Duration {
		if len(all) == 0 {
			return 0
		}
		return all[min(len(all)-1, int(q*float64(len(all))))]
	}
	fmt.Printf("clients=%d duration=%s cpus=%d funcs=%s\n", *conc, elapsed.Round(time.Millisecond), runtime.NumCPU(), *funcs)
	fmt.Printf("requests ok=%d failed=%d app_errors=%d  throughput=%.0f req/s\n",
		ok.Load(), failed.Load(), appErr.Load(), float64(ok.Load())/elapsed.Seconds())
	fmt.Printf("latency p50=%s p90=%s p99=%s max=%s\n", p(.5).Round(time.Microsecond), p(.9).Round(time.Microsecond),
		p(.99).Round(time.Microsecond), p(1).Round(time.Microsecond))
	if failed.Load() > 0 || appErr.Load() > 0 {
		os.Exit(1)
	}
}
