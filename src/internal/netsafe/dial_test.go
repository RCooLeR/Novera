package netsafe

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

type scriptedResolver struct {
	mu      sync.Mutex
	answers [][]netip.Addr
	calls   int
}

func (r *scriptedResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if len(r.answers) == 0 {
		return nil, errors.New("no scripted answer")
	}
	answer := r.answers[0]
	if len(r.answers) > 1 {
		r.answers = r.answers[1:]
	}
	return answer, nil
}

func successfulRecordingDial(t *testing.T, addresses *[]string) DialContextFunc {
	t.Helper()
	return func(_ context.Context, _ string, address string) (net.Conn, error) {
		*addresses = append(*addresses, address)
		client, server := net.Pipe()
		t.Cleanup(func() {
			_ = client.Close()
			_ = server.Close()
		})
		return client, nil
	}
}

func TestPolicyDialContextRejectsPrivateMetadataAndMixedAnswers(t *testing.T) {
	tests := []struct {
		name   string
		host   string
		answer []netip.Addr
	}{
		{name: "metadata", host: "attacker.example", answer: []netip.Addr{netip.MustParseAddr("169.254.169.254")}},
		{name: "private", host: "attacker.example", answer: []netip.Addr{netip.MustParseAddr("10.1.2.3")}},
		{name: "loopback through DNS", host: "attacker.example", answer: []netip.Addr{netip.MustParseAddr("127.0.0.1")}},
		{name: "mixed answer fails closed", host: "attacker.example", answer: []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("192.168.1.10")}},
		{name: "localhost cannot resolve public", host: "localhost", answer: []netip.Addr{netip.MustParseAddr("93.184.216.34")}},
		{name: "scoped literal", host: "2001:db8::1%test"},
		{name: "scoped answer", host: "provider.example", answer: []netip.Addr{netip.MustParseAddr("2001:db8::1%test")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolver := &scriptedResolver{answers: [][]netip.Addr{tt.answer}}
			var dialed []string
			dial := PolicyDialContext(resolver, successfulRecordingDial(t, &dialed))
			if _, err := dial(context.Background(), "tcp", net.JoinHostPort(tt.host, "443")); err == nil {
				t.Fatal("unsafe resolution was accepted")
			}
			if len(dialed) != 0 {
				t.Fatalf("unsafe answer reached the network dialer: %v", dialed)
			}
		})
	}
}

func TestPolicyDialContextPinsVettedNumericAddress(t *testing.T) {
	resolver := &scriptedResolver{answers: [][]netip.Addr{{netip.MustParseAddr("93.184.216.34")}}}
	var dialed []string
	dial := PolicyDialContext(resolver, successfulRecordingDial(t, &dialed))
	conn, err := dial(context.Background(), "tcp", "provider.example:443")
	if err != nil {
		t.Fatalf("dial public answer: %v", err)
	}
	_ = conn.Close()
	if len(dialed) != 1 || dialed[0] != "93.184.216.34:443" {
		t.Fatalf("dialed %v, want the vetted numeric address", dialed)
	}
}

func TestPolicyDialContextAllowsOnlyExplicitLoopbackNames(t *testing.T) {
	resolver := &scriptedResolver{answers: [][]netip.Addr{{netip.MustParseAddr("127.0.0.1")}}}
	var dialed []string
	dial := PolicyDialContext(resolver, successfulRecordingDial(t, &dialed))
	conn, err := dial(context.Background(), "tcp", "localhost:11434")
	if err != nil {
		t.Fatalf("dial explicit local provider: %v", err)
	}
	_ = conn.Close()
	if len(dialed) != 1 || dialed[0] != "127.0.0.1:11434" {
		t.Fatalf("dialed %v", dialed)
	}
}

func TestPolicyDialContextRevalidatesRebindingOnEveryConnection(t *testing.T) {
	resolver := &scriptedResolver{answers: [][]netip.Addr{
		{netip.MustParseAddr("93.184.216.34")},
		{netip.MustParseAddr("169.254.169.254")},
	}}
	var dialed []string
	dial := PolicyDialContext(resolver, successfulRecordingDial(t, &dialed))
	first, err := dial(context.Background(), "tcp", "rebind.example:443")
	if err != nil {
		t.Fatalf("first public resolution: %v", err)
	}
	_ = first.Close()
	if _, err := dial(context.Background(), "tcp", "rebind.example:443"); err == nil {
		t.Fatal("rebound metadata address was accepted")
	}
	if len(dialed) != 1 {
		t.Fatalf("rebound address reached dialer: %v", dialed)
	}
}

func TestValidateEndpointRejectsLiteralNonPublicDestinations(t *testing.T) {
	for _, rawURL := range []string{
		"http://169.254.169.254/latest/meta-data",
		"http://10.0.0.1/api",
		"http://192.168.1.1/api",
		"http://[fe80::1]/api",
		"https://[2001:db8::1%25test]/api",
		"https://[::1%25test]/api",
		"http://metadata.google.internal./computeMetadata/v1",
	} {
		if err := ValidateEndpoint(rawURL); err == nil {
			t.Errorf("ValidateEndpoint(%q) accepted a non-public destination", rawURL)
		}
	}
	for _, rawURL := range []string{"http://localhost:11434/v1", "http://127.0.0.1:11434/v1", "http://[::1]:11434/v1", "https://provider.example/v1"} {
		if err := ValidateEndpoint(rawURL); err != nil {
			t.Errorf("ValidateEndpoint(%q) = %v", rawURL, err)
		}
	}
}

func TestNewTransportDisablesAmbientProxyResolution(t *testing.T) {
	transport := NewTransport()
	if transport.Proxy != nil {
		t.Fatal("policy transport permits an ambient proxy to resolve the target")
	}
	if transport.DialContext == nil {
		t.Fatal("policy transport has no dial-time destination enforcement")
	}
	if message := unsafeCredentialTransportMessage; !strings.Contains(message, "https://") {
		t.Fatal("credential guidance no longer explains the secure transport requirement")
	}
}

func TestPolicyRejectsTransitionDestinations(t *testing.T) {
	for _, host := range []string{"::10.0.0.1", "64:ff9b::a00:1", "64:ff9b:1::1", "2001:0::1", "2002:a00:1::", "fec0::1", "64:ff9b::a00:1%25test", "64:ff9b:1::1%25test", "2002:a00:1::%25test"} {
		if ValidateEndpoint("https://["+host+"]") == nil {
			t.Errorf("accepted transition address %s", host)
		}
	}
}

func TestPolicyDialSharesDeadlineAcrossVettedRoutes(t *testing.T) {
	resolver := &scriptedResolver{answers: [][]netip.Addr{{netip.MustParseAddr("2606:4700:4700::1111"), netip.MustParseAddr("1.1.1.1")}}}
	var deadlines []time.Time
	dial := PolicyDialContext(resolver, func(ctx context.Context, _, _ string) (net.Conn, error) {
		d, ok := ctx.Deadline()
		if !ok {
			t.Fatal("missing dial deadline")
		}
		deadlines = append(deadlines, d)
		return nil, context.DeadlineExceeded
	})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	_, err := dial(ctx, "tcp", "provider.example:443")
	if err == nil || len(deadlines) != 2 || deadlines[1].Sub(deadlines[0]) < time.Second {
		t.Fatalf("unexpected route deadlines %v, err %v", deadlines, err)
	}
}

func TestPolicyRejectsScopedAndSiteLocalAddressesBeforeDial(t *testing.T) {
	for _, host := range []string{"64:ff9b::a00:1%test", "64:ff9b:1::1%test", "2002:a00:1::%test", "2001::1%test", "2606:4700:4700::1111%test", "::ffff:127.0.0.1%test", "fec0::1"} {
		t.Run(host, func(t *testing.T) {
			addr := netip.MustParseAddr(host)
			if !isBlockedAddress(addr) {
				t.Fatal("scoped/site-local address passed the shared classifier")
			}
			for _, literal := range []bool{false, true} {
				resolver := &scriptedResolver{answers: [][]netip.Addr{{addr}}}
				var dialed []string
				dial := PolicyDialContext(resolver, successfulRecordingDial(t, &dialed))
				target := "provider.example"
				if literal {
					target = host
				}
				if _, err := dial(t.Context(), "tcp", net.JoinHostPort(target, "443")); err == nil || len(dialed) != 0 {
					t.Fatalf("unsafe target reached dial: literal=%v addresses=%v error=%v", literal, dialed, err)
				}
			}
		})
	}
}
