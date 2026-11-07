// Command probe is the Phase 0a SIP probe for the Hikvision KV8413.
//
// It registers the four button identities on the door station, logs every
// raw SIP datagram (with digest secrets redacted) and reacts to INVITEs in a
// configurable way, so we can learn how the device really behaves before
// writing the production SIP layer. See tools/probe/README.md.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/sailesh/butler/internal/bridge"
	"github.com/sailesh/butler/internal/isapi"
)

// passwordEnv is read from the environment rather than a flag so the SIP
// password never lands in shell history or `ps` output.
const (
	passwordEnv      = "PROBE_SIP_PASSWORD"
	isapiPasswordEnv = "PROBE_ISAPI_PASSWORD" // the station's web/admin password
)

type options struct {
	isapiURL  string
	isapiUser string
	echo      bool
	webAddr   string
	webTLS    bool
	record    string
	station   string
	localIP   string
	basePort  int
	ports     string
	users     []string
	expires   int
	logPath   string
	beh       behaviour
}

func parseFlags(args []string) (options, error) {
	var o options
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	fs.StringVar(&o.station, "station", "", "door station SIP address host:port (port usually 5065)")
	fs.StringVar(&o.localIP, "local-ip", "", "this machine's LAN IP, used for binding, Via and Contact")
	fs.IntVar(&o.basePort, "port", 5060, "local SIP UDP port (separate mode uses port..port+3)")
	fs.StringVar(&o.ports, "ports", "shared", "shared: one socket for all identities; separate: one socket each")
	users := fs.String("users", "10010110001,10010110002,10010110003,10010110004", "comma-separated SIP usernames, in button order")
	fs.IntVar(&o.expires, "expires", 300, "requested REGISTER Expires in seconds")
	fs.StringVar(&o.logPath, "log", "", "also append the raw trace to this file (e.g. docs/captures/press-button1.log)")
	fs.BoolVar(&o.beh.answer, "answer", false, "answer INVITEs with 200 OK + SDP")
	fs.BoolVar(&o.beh.decline, "decline", false, "reject INVITEs with 603 Decline")
	fs.DurationVar(&o.beh.answerAfter, "answer-after", 3*time.Second, "ring this long before answering/declining")
	fs.DurationVar(&o.beh.byeAfter, "bye-after", 10*time.Second, "after answering, send BYE after this long (0 = wait for station)")
	fs.BoolVar(&o.beh.byeDirect, "bye-direct", false, "send our BYE straight to the station's Contact (port 5060), not via its Record-Route proxy (5065)")
	fs.DurationVar(&o.beh.maxRing, "max-ring", 120*time.Second, "in ring-only mode, stop watching after this long")
	fs.IntVar(&o.beh.rtpPort, "rtp-port", 40000, "local UDP port advertised in our SDP answer")
	fs.BoolVar(&o.beh.tone, "tone", false, "after answering, send a 440 Hz PCMU test tone to the station (listen at the door)")
	fs.StringVar(&o.isapiURL, "isapi", "", "door station ISAPI base URL, e.g. http://192.0.2.204 (password from "+isapiPasswordEnv+")")
	fs.StringVar(&o.isapiUser, "isapi-user", "admin", "ISAPI username")
	fs.BoolVar(&o.beh.isapiHangup, "isapi-hangup", false, "ring, then end the call with ISAPI hangUp after -answer-after (needs -isapi)")
	fs.BoolVar(&o.echo, "echo", false, "send the station's audio straight back to it (hear yourself at the door; stop if it howls)")
	fs.StringVar(&o.webAddr, "web", "", "serve the WebRTC bridge test page on this address, e.g. 127.0.0.1:8080 (needs -answer; video on -rtp-port+2)")
	fs.BoolVar(&o.webTLS, "web-tls", false, "serve the bridge page over HTTPS with a throwaway self-signed certificate (lets a phone use its mic)")
	fs.StringVar(&o.record, "record", "", "save the station's PCMU audio to this .wav file (e.g. docs/captures/visitor.wav)")
	if err := fs.Parse(args); err != nil {
		return o, err
	}

	o.users = strings.Split(*users, ",")
	switch {
	case o.station == "":
		return o, fmt.Errorf("-station is required")
	case net.ParseIP(o.localIP) == nil:
		return o, fmt.Errorf("-local-ip must be an IP address, got %q", o.localIP)
	case o.ports != "shared" && o.ports != "separate":
		return o, fmt.Errorf("-ports must be shared or separate")
	case o.beh.answer && o.beh.decline:
		return o, fmt.Errorf("-answer and -decline are mutually exclusive")
	case o.beh.isapiHangup && o.isapiURL == "":
		return o, fmt.Errorf("-isapi-hangup needs -isapi")
	case o.beh.isapiHangup && (o.beh.answer || o.beh.decline):
		return o, fmt.Errorf("-isapi-hangup cannot be combined with -answer or -decline")
	case o.echo && o.beh.tone:
		return o, fmt.Errorf("-echo and -tone both send audio; use one at a time")
	case o.webAddr != "" && !o.beh.answer:
		return o, fmt.Errorf("-web needs -answer")
	case o.webAddr != "" && (o.echo || o.beh.tone):
		return o, fmt.Errorf("-web sends the browser's mic to the door; drop -echo and -tone")
	case o.webTLS && o.webAddr == "":
		return o, fmt.Errorf("-web-tls needs -web")
	}
	if _, _, err := net.SplitHostPort(o.station); err != nil {
		return o, fmt.Errorf("-station must be host:port: %w", err)
	}
	return o, nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "probe:", err)
		os.Exit(1)
	}
}

func run() error {
	opts, err := parseFlags(os.Args[1:])
	if err != nil {
		return err
	}
	password := os.Getenv(passwordEnv)
	if password == "" {
		return fmt.Errorf("set %s to the door station's SIP session password", passwordEnv)
	}

	// Everything (raw SIP + our event log) goes to stdout and, optionally, a file.
	var out io.Writer = os.Stdout
	if opts.logPath != "" {
		f, err := os.OpenFile(opts.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("open log: %w", err)
		}
		defer f.Close()
		out = io.MultiWriter(os.Stdout, f)
	}
	log := slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelInfo}))
	setTraceOutput(out)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if opts.isapiURL != "" {
		pw := os.Getenv(isapiPasswordEnv)
		if pw == "" {
			return fmt.Errorf("set %s to the door station's admin password", isapiPasswordEnv)
		}
		c, err := isapi.New(opts.isapiURL, opts.isapiUser, pw, 5*time.Second)
		if err != nil {
			return err
		}
		opts.beh.isapi = c
	}

	rtpConn, err := listenRTP(opts.localIP, opts.beh.rtpPort)
	if err != nil {
		return err
	}
	opts.beh.rtpConn = rtpConn

	var (
		videoConn  net.PacketConn
		web        *webServer
		toBrowserA func([]byte, net.Addr)
		toBrowserV func([]byte, net.Addr)
	)
	if opts.webAddr != "" {
		if web, videoConn, err = setupBridge(&opts, rtpConn, log); err != nil {
			rtpConn.Close()
			return err
		}
		toBrowserA, toBrowserV = web.hub.stationAudio, web.hub.stationVideo
	}

	// A nil *ulawWAV stored in an io.Writer would not compare equal to nil,
	// so only assign rec when recording is on.
	var rec io.Writer
	if opts.record != "" {
		w, err := createULawWAV(opts.record)
		if err != nil {
			rtpConn.Close()
			return err
		}
		// Runs after sockets.Wait() below, so the sink has stopped writing.
		defer func() {
			if err := w.Close(); err != nil {
				log.Error("finishing recording failed", "err", err)
			} else {
				log.Info("recording saved", "path", opts.record)
			}
		}()
		rec = w
	}

	endpoints, err := buildEndpoints(opts, log)
	if err != nil {
		return err
	}

	// The sockets get their own context so they outlive ctx: on Ctrl-C the
	// registrars still need them to send the un-REGISTER, and only then do we
	// close them.
	sockCtx, closeSockets := context.WithCancel(context.Background())
	defer closeSockets()

	var sockets, registrars sync.WaitGroup
	errs := make(chan error, len(endpoints)+1)
	goRun := func(f func() error) {
		sockets.Add(1)
		go func() {
			defer sockets.Done()
			if err := f(); err != nil {
				errs <- err
				stop() // one fatal error shuts the whole probe down
			}
		}()
	}

	goRun(func() error { return runRTPSink(sockCtx, rtpConn, rec, opts.echo, toBrowserA, log) })
	if web != nil {
		goRun(func() error {
			return runRTPSink(sockCtx, videoConn, nil, false, toBrowserV, log.With("stream", "video"))
		})
		goRun(func() error { return serveWeb(ctx, opts.webAddr, opts.webTLS, opts.localIP, web) })
	}
	for _, ep := range endpoints {
		goRun(func() error { return ep.listen(sockCtx) })
	}
	// Give the listeners a moment to bind before we send REGISTERs from them.
	time.Sleep(200 * time.Millisecond)

	for _, ep := range endpoints {
		for user := range ep.users {
			r := &registrar{ep: ep, user: user, password: password, station: opts.station, expires: opts.expires, log: log}
			registrars.Add(1)
			go func() {
				defer registrars.Done()
				r.run(ctx)
			}()
		}
	}

	log.Info("probe running; press doorbell buttons now, Ctrl-C to stop",
		"station", opts.station, "ports_mode", opts.ports, "answer", opts.beh.answer, "decline", opts.beh.decline, "tone", opts.beh.tone, "echo", opts.echo, "web", opts.webAddr, "isapi", opts.isapiURL, "isapi_hangup", opts.beh.isapiHangup, "record", opts.record)
	<-ctx.Done()
	registrars.Wait() // every un-REGISTER has been answered or timed out
	closeSockets()
	sockets.Wait()
	for _, ep := range endpoints {
		ep.ua.Close()
	}

	close(errs)
	for err := range errs {
		return err
	}
	return nil
}

// buildEndpoints creates one shared socket or one socket per identity.
func buildEndpoints(o options, log *slog.Logger) ([]*endpoint, error) {
	active := &atomic.Int32{}
	if o.ports == "shared" {
		users := map[string]int{}
		for i, u := range o.users {
			users[u] = i + 1
		}
		ep, err := newEndpoint(o.localIP, o.basePort, users, o.beh, active, log)
		if err != nil {
			return nil, err
		}
		return []*endpoint{ep}, nil
	}

	var eps []*endpoint
	for i, u := range o.users {
		ep, err := newEndpoint(o.localIP, o.basePort+i, map[string]int{u: i + 1}, o.beh, active, log)
		if err != nil {
			return nil, err
		}
		eps = append(eps, ep)
	}
	return eps, nil
}

// setupBridge prepares -web mode: a second socket for the door's video, and
// a WebRTC bridge that offers only our LAN address as an ICE candidate.
func setupBridge(opts *options, audioConn net.PacketConn, log *slog.Logger) (*webServer, net.PacketConn, error) {
	opts.beh.videoPort = opts.beh.rtpPort + 2 // RTP convention: even ports, RTCP on +1
	videoConn, err := listenRTP(opts.localIP, opts.beh.videoPort)
	if err != nil {
		return nil, nil, err
	}
	doorIP, err := resolveHost(opts.station)
	if err != nil {
		videoConn.Close()
		return nil, nil, err
	}
	var se webrtc.SettingEngine
	lan := net.ParseIP(opts.localIP)
	se.SetIPFilter(func(ip net.IP) bool { return ip.Equal(lan) })
	br, err := bridge.New(bridge.Config{SettingEngine: se, Log: log.With("part", "webrtc")})
	if err != nil {
		videoConn.Close()
		return nil, nil, err
	}
	token, err := newToken()
	if err != nil {
		videoConn.Close()
		return nil, nil, err
	}
	hub := newMediaHub(br, audioConn, doorIP, log.With("part", "bridge"))
	opts.beh.media = hub
	return &webServer{hub: hub, token: token, log: log.With("part", "web")}, videoConn, nil
}

// resolveHost returns the IP of a host:port address (the door station).
func resolveHost(hostport string) (net.IP, error) {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		return nil, fmt.Errorf("door address: %w", err)
	}
	addr, err := net.ResolveIPAddr("ip4", host)
	if err != nil {
		return nil, fmt.Errorf("resolve door address: %w", err)
	}
	return addr.IP, nil
}
