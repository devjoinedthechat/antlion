package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/devjoinedthechat/antlion/internal/alert"
	"github.com/devjoinedthechat/antlion/internal/api"
	"github.com/devjoinedthechat/antlion/internal/collector"
	"github.com/devjoinedthechat/antlion/internal/store"
	"github.com/devjoinedthechat/antlion/internal/trap"
	"github.com/devjoinedthechat/antlion/internal/ui"
)

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

type serveConfig struct {
	db, collectorAddr, manageAddr, publicURL string
	dnsAddr, dnsZone, dnsA, dnsAAAA, dnsNS   string
	trustedProxies                           string
	mazeDelay                                time.Duration
	blockPrivateSinks                        bool
}

func serve(ctx context.Context, args []string) error {
	var c serveConfig
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.StringVar(&c.db, "db", env("ANTLION_DB", "antlion.db"), "path of the SQLite database")
	fs.StringVar(&c.collectorAddr, "collector", env("ANTLION_COLLECTOR", ":8080"), "public address the bait points at")
	fs.StringVar(&c.manageAddr, "manage", env("ANTLION_MANAGE", "127.0.0.1:8081"), "address of the API and dashboard; keep it off the public internet")
	fs.StringVar(&c.publicURL, "public-url", env("ANTLION_PUBLIC_URL", "http://localhost:8080"), "URL the collector is reachable at from a planted trap")
	fs.StringVar(&c.dnsAddr, "dns", env("ANTLION_DNS", ""), "address of the DNS collector, such as :53 (off when empty)")
	fs.StringVar(&c.dnsZone, "dns-zone", env("ANTLION_DNS_ZONE", ""), "zone delegated to the DNS collector, such as t.example.com; several, comma-separated, are allowed")
	fs.StringVar(&c.dnsA, "dns-a", env("ANTLION_DNS_A", ""), "IPv4 address returned for trap names, normally this server")
	fs.StringVar(&c.dnsAAAA, "dns-aaaa", env("ANTLION_DNS_AAAA", ""), "IPv6 address returned for trap names")
	fs.StringVar(&c.dnsNS, "dns-ns", env("ANTLION_DNS_NS", ""), "name server host given in SOA and NS answers")
	fs.StringVar(&c.trustedProxies, "trusted-proxies", env("ANTLION_TRUSTED_PROXIES", ""), "comma-separated networks whose X-Forwarded-For is believed")
	fs.DurationVar(&c.mazeDelay, "maze-delay", 400*time.Millisecond, "pause between lines of a maze page")
	fs.BoolVar(&c.blockPrivateSinks, "block-private-sinks", env("ANTLION_BLOCK_PRIVATE_SINKS", "") == "1", "refuse alert destinations on private addresses (set this when others can add sinks)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	pub, err := url.Parse(c.publicURL)
	if err != nil || (pub.Scheme != "http" && pub.Scheme != "https") || pub.Host == "" {
		return fmt.Errorf("--public-url %q is not an http or https URL", c.publicURL)
	}
	ep := trap.Endpoints{BaseURL: strings.TrimRight(c.publicURL, "/")}
	if (c.dnsAddr == "") != (c.dnsZone == "") {
		return errors.New("--dns and --dns-zone go together: set both or neither")
	}
	for _, z := range strings.Split(c.dnsZone, ",") {
		if z = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(z), ".")); z != "" {
			ep.DNSZones = append(ep.DNSZones, z+".")
		}
	}
	if c.dnsA != "" && net.ParseIP(c.dnsA).To4() == nil {
		return fmt.Errorf("--dns-a %q is not an IPv4 address", c.dnsA)
	}
	if c.dnsAAAA != "" && net.ParseIP(c.dnsAAAA) == nil {
		return fmt.Errorf("--dns-aaaa %q is not an IP address", c.dnsAAAA)
	}
	var proxies []*net.IPNet
	for _, cidr := range strings.Split(c.trustedProxies, ",") {
		if cidr = strings.TrimSpace(cidr); cidr == "" {
			continue
		}
		_, n, err := net.ParseCIDR(cidr)
		if err != nil {
			return fmt.Errorf("--trusted-proxies: %w", err)
		}
		proxies = append(proxies, n)
	}

	st, err := store.OpenSQLite(c.db)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer st.Close()

	key, created, err := api.Bootstrap(ctx, st, time.Now().UTC())
	if err != nil {
		return err
	}
	if created {
		fmt.Fprintf(os.Stderr, "\n  First start. Your API key, shown this once:\n\n      %s\n\n  Sign in at http://%s and set ANTLION_KEY for the command line.\n\n", key, c.manageAddr)
	}
	cookieKey, err := cookieKey(ctx, st)
	if err != nil {
		return err
	}

	now := func() time.Time { return time.Now().UTC() }
	pipe := &collector.Pipeline{Store: st, Log: log, Now: now}
	col := &collector.HTTP{Pipeline: pipe, Maze: collector.NewMaze(c.mazeDelay, 64), Endpoints: ep, TrustedProxies: proxies}
	svc := &api.Service{Store: st, Endpoints: ep, Client: alert.NewClient(c.blockPrivateSinks), Now: now, Log: log}
	disp := &alert.Dispatcher{Store: st, Client: svc.Client, Log: log, Now: now}

	manage := http.NewServeMux()
	manage.Handle("/v1/", svc.Handler())
	manage.Handle("/", ui.New(svc, cookieKey).Handler())

	collectorSrv := &http.Server{Addr: c.collectorAddr, Handler: col.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10}
	manageSrv := &http.Server{Addr: c.manageAddr, Handler: manage, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errc := make(chan error, 3)
	go func() { errc <- listen("collector", collectorSrv) }()
	go func() { errc <- listen("management", manageSrv) }()
	go disp.Run(ctx)
	if c.dnsAddr != "" {
		d := &collector.DNS{Pipeline: pipe, Zones: ep.DNSZones, A: net.ParseIP(c.dnsA), AAAA: net.ParseIP(c.dnsAAAA), NS: c.dnsNS}
		go func() {
			if err := d.ListenAndServe(ctx, c.dnsAddr); err != nil {
				errc <- fmt.Errorf("dns: %w", err)
			}
		}()
		log.Info("dns collector listening", "addr", c.dnsAddr, "zones", strings.Join(ep.DNSZones, ","))
	}
	log.Info("collector listening", "addr", c.collectorAddr, "public_url", ep.BaseURL)
	log.Info("management listening", "addr", c.manageAddr)

	select {
	case err = <-errc:
	case <-ctx.Done():
	}
	cancel()
	shut, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	collectorSrv.Shutdown(shut)
	manageSrv.Shutdown(shut)
	return err
}

func listen(name string, srv *http.Server) error {
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// cookieKey returns the key that signs dashboard sessions, creating it on
// first use. Keeping it in the database lets sessions survive a restart.
func cookieKey(ctx context.Context, st store.Store) ([]byte, error) {
	v, err := st.Meta(ctx, "cookie_key")
	if err == nil {
		return hex.DecodeString(v)
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return key, st.SetMeta(ctx, "cookie_key", hex.EncodeToString(key))
}
