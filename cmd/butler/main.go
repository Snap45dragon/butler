// Command butler is the doorbell service: it answers the KV8413 door
// station's calls and connects them to the call page in your browser.
//
//	butler -door 192.0.2.204:5065 -local-ip 192.0.2.155
//
// Then open the link it prints. See README.md.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/pion/webrtc/v4"

	"github.com/sailesh/butler/internal/bridge"
	"github.com/sailesh/butler/internal/call"
	"github.com/sailesh/butler/internal/door"
	"github.com/sailesh/butler/internal/web"
)

// tokenEnv holds the web token, so the link stays the same across restarts.
// Without it a new token is made on every start.
const tokenEnv = "BUTLER_WEB_TOKEN"

type options struct {
	door      string
	localIP   string
	sipPort   int
	mediaPort int
	listen    string
	tls       bool
	tlsCert   string
	tlsKey    string
	trace     bool
	debug     bool
}

func parseFlags(args []string) (options, error) {
	var o options
	fs := flag.NewFlagSet("butler", flag.ContinueOnError)
	fs.StringVar(&o.door, "door", "", "the door station's SIP server, host:port (e.g. 192.0.2.204:5065)")
	fs.StringVar(&o.localIP, "local-ip", "", "this machine's LAN IP, which the door sends calls and media to")
	fs.IntVar(&o.sipPort, "sip-port", 5060, "local SIP UDP port")
	fs.IntVar(&o.mediaPort, "media-port", 40000, "local RTP port for audio; video uses the port 2 above")
	fs.StringVar(&o.listen, "listen", "127.0.0.1:8080", "address for the call page; use :8443 with -tls for phones")
	fs.BoolVar(&o.tls, "tls", false, "serve HTTPS with a self-signed certificate (for development; phones need HTTPS for the microphone)")
	fs.StringVar(&o.tlsCert, "tls-cert", "", "serve HTTPS with this certificate file (PEM, full chain), reloaded when it is renewed")
	fs.StringVar(&o.tlsKey, "tls-key", "", "the private key file for -tls-cert (PEM, mode 600)")
	fs.BoolVar(&o.trace, "trace", false, "log every raw SIP message (for diagnosing the door)")
	fs.BoolVar(&o.debug, "debug", false, "verbose logging")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if _, _, err := net.SplitHostPort(o.door); err != nil {
		return o, fmt.Errorf("-door must be host:port, e.g. 192.0.2.204:5065")
	}
	if net.ParseIP(o.localIP) == nil {
		return o, fmt.Errorf("-local-ip must be this machine's LAN IP address, got %q", o.localIP)
	}
	if _, _, err := net.SplitHostPort(o.listen); err != nil {
		return o, fmt.Errorf("-listen must be host:port: %w", err)
	}
	switch {
	case o.tlsCert != "" && o.tlsKey == "":
		return o, fmt.Errorf("-tls-cert needs -tls-key")
	case o.tlsKey != "" && o.tlsCert == "":
		return o, fmt.Errorf("-tls-key needs -tls-cert")
	case o.tls && o.tlsCert != "":
		return o, fmt.Errorf("use either -tls (self-signed) or -tls-cert and -tls-key, not both")
	}
	return o, nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "butler:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	o, err := parseFlags(args)
	if err != nil {
		return err
	}
	level := slog.LevelInfo
	if o.debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	if o.trace {
		door.SetTrace(os.Stderr)
	}

	// A token from the environment stays out of the log: the link shows the
	// variable's name instead.
	token, tokenHint := os.Getenv(tokenEnv), "$"+tokenEnv
	if token == "" {
		tokenHint = ""
		if token, err = web.NewToken(); err != nil {
			return err
		}
		log.Info("no " + tokenEnv + " set; the link changes on every start")
	}

	// The call manager and the door each need the other: the door reports
	// rings and media to the manager, the manager tells the door to answer.
	calls := call.New(log.With("part", "call"))
	d, err := door.New(door.Config{
		Station: o.door, LocalIP: o.localIP, SIPPort: o.sipPort, AudioPort: o.mediaPort,
		Log: log.With("part", "door"),
	}, calls)
	if err != nil {
		return err
	}
	calls.SetDoor(d)

	// Offer browsers only our LAN address, not VPN or container interfaces.
	var se webrtc.SettingEngine
	lan := net.ParseIP(o.localIP)
	se.SetIPFilter(func(ip net.IP) bool { return ip.Equal(lan) })
	br, err := bridge.New(bridge.Config{SettingEngine: se, Log: log.With("part", "webrtc")})
	if err != nil {
		return err
	}
	srv, err := web.New(web.Config{
		Calls: calls, Token: token, TokenHint: tokenHint, Log: log.With("part", "web"),
		NewSession: func(ctx context.Context, offer webrtc.SessionDescription, onTalk func([]byte)) (web.Session, webrtc.SessionDescription, error) {
			s, answer, err := br.NewSession(ctx, offer, onTalk)
			if err != nil {
				return nil, answer, err // a nil *bridge.Session must not become a non-nil web.Session
			}
			return s, answer, nil
		},
	})
	if err != nil {
		return fmt.Errorf("%s: %w", tokenEnv, err)
	}
	// HTTPS: a real certificate from files, or a self-signed one for
	// development. The link then uses the certificate's name, which is what
	// the browser checks.
	var getCert web.GetCertFunc
	linkHost := o.localIP
	switch {
	case o.tlsCert != "":
		files, err := web.LoadCertFiles(o.tlsCert, o.tlsKey, log.With("part", "tls"))
		if err != nil {
			return err
		}
		getCert = files.GetCertificate
		if host := files.Host(); host != "" {
			linkHost = host
		}
	case o.tls:
		c, err := web.SelfSignedCert(o.localIP)
		if err != nil {
			return err
		}
		getCert = func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &c, nil }
	}

	// Run the door and the web server; if either stops, stop both.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, f := range []func() error{
		func() error { return d.Run(ctx) },
		func() error { return srv.Serve(ctx, o.listen, getCert, linkHost) },
	} {
		wg.Go(func() {
			if err := f(); err != nil {
				errs <- err
			}
			cancel()
		})
	}
	wg.Wait()
	close(errs)
	return errors.Join(collect(errs)...)
}

func collect(errs <-chan error) []error {
	var out []error
	for err := range errs {
		out = append(out, err)
	}
	return out
}

// Compile-time checks that the real types fit the interfaces they're used as.
var (
	_ call.Door   = (*door.Door)(nil)
	_ web.Session = (*bridge.Session)(nil)
)
