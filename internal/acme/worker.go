package acme

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/go-acme/lego/v4/certificate"
	"github.com/go-acme/lego/v4/challenge/dns01"
	"github.com/go-acme/lego/v4/lego"
	"github.com/go-acme/lego/v4/registration"
	"github.com/orbishub/orbishub/internal/model"
)

type issueRequest struct {
	Email, Challenge, DNSConfig string
	AccountKey                  []byte
	Domains                     []string
}

type issueEvent struct {
	Challenges      []string
	Token, Answer   string
	CertPEM, KeyPEM string
	Error           string
}

func (i *LegoIssuer) obtain(ctx context.Context, c *model.Certificate) (string, string, error) {
	key, err := i.accountKey(c.ACMEEmail)
	if err != nil {
		return "", "", err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", "", err
	}
	path, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	// Lego's DNS SDKs and propagation/backoff loops do not accept a context.
	// Process cancellation interrupts those waits and reaps the worker on exit.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "acme-issue")
	cmd.Env = acmeWorkerEnv()
	req := issueRequest{Email: c.ACMEEmail, Challenge: c.ACMEChallenge, DNSConfig: c.DNSConfigJSON,
		AccountKey: der, Domains: append([]string{c.Domain}, c.SANDomains...)}
	return i.runWorker(ctx, cmd, req)
}

func acmeWorkerEnv() []string {
	allow := []string{
		"PATH", "HOME", "USERPROFILE", "TMPDIR", "TMP", "TEMP", "SYSTEMROOT", "TZ",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
		"SSL_CERT_FILE", "SSL_CERT_DIR",
	}
	env := make([]string, 0, len(allow))
	for _, k := range allow {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func (i *LegoIssuer) runWorker(ctx context.Context, cmd *exec.Cmd, req issueRequest) (string, string, error) {
	input, err := cmd.StdinPipe()
	if err != nil {
		return "", "", err
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		return "", "", err
	}
	defer output.Close()
	var release func()
	defer func() {
		if release != nil {
			release()
		}
	}()
	if err = cmd.Start(); err != nil {
		return "", "", err
	}
	defer func() {
		// A broken protocol or cancelled request must never leave a live helper.
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	writer, reader := json.NewEncoder(input), json.NewDecoder(output)
	if err = writer.Encode(req); err != nil {
		return "", "", err
	}
	var result issueEvent
	for {
		var event issueEvent
		err = reader.Decode(&event)
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", "", err
		}
		if len(event.Challenges) > 0 {
			if release != nil {
				return "", "", errors.New("duplicate ACME challenge reservation")
			}
			release, err = i.reserveChallenges(ctx, event.Challenges)
			if err != nil {
				return "", "", err
			}
			if err = writer.Encode(true); err != nil {
				return "", "", err
			}
			continue
		}
		if event.Token == "" {
			result = event
			continue
		}
		i.tokens.Store(event.Token, event.Answer)
		defer i.tokens.CompareAndDelete(event.Token, event.Answer)
		// Make the token visible on the hub before the worker asks the CA to check it.
		if err = writer.Encode(true); err != nil {
			return "", "", err
		}
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	if err != nil {
		return "", "", fmt.Errorf("ACME worker: %w", err)
	}
	if result.Error != "" {
		return "", "", errors.New(result.Error)
	}
	if result.CertPEM == "" || result.KeyPEM == "" {
		return "", "", errors.New("ACME worker returned no certificate")
	}
	return result.CertPEM, result.KeyPEM, nil
}

type workerHTTP01 struct {
	mu  sync.Mutex
	in  *json.Decoder
	out *json.Encoder
}

func (h *workerHTTP01) Present(domain, token, key string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.out.Encode(issueEvent{Token: token, Answer: key}); err != nil {
		return err
	}
	var ack bool
	return h.in.Decode(&ack)
}

func (*workerHTTP01) CleanUp(domain, token, key string) error { return nil }

// ServeIssue is the internal acme-issue subcommand. Only anonymous pipes carry
// credentials, PEM material and challenge tokens between the hub and its worker.
func ServeIssue(input io.Reader, output io.Writer) error {
	handler := workerHTTP01{in: json.NewDecoder(input), out: json.NewEncoder(output)}
	var req issueRequest
	if err := handler.in.Decode(&req); err != nil {
		return err
	}
	result, err := issueWithLego(req, &handler)
	if err != nil {
		return handler.out.Encode(issueEvent{Error: err.Error()})
	}
	return handler.out.Encode(issueEvent{CertPEM: string(result.Certificate), KeyPEM: string(result.PrivateKey)})
}

func issueWithLego(req issueRequest, handler *workerHTTP01) (*certificate.Resource, error) {
	key, err := x509.ParseECPrivateKey(req.AccountKey)
	if err != nil {
		return nil, err
	}
	a := &account{email: req.Email, key: key}
	client, err := lego.NewClient(lego.NewConfig(a))
	if err != nil {
		return nil, err
	}
	// ACME newAccount is idempotent for a given account key.
	a.reg, err = client.Registration.Register(registration.RegisterOptions{TermsOfServiceAgreed: true})
	if err != nil {
		return nil, fmt.Errorf("ACME account registration: %w", err)
	}
	switch req.Challenge {
	case "http-01":
		err = client.Challenge.SetHTTP01Provider(handler)
	default:
		p, e := dnsProvider(req.Challenge, req.DNSConfig)
		if e != nil {
			return nil, e
		}
		names := make([]string, 0, len(req.Domains))
		for _, domain := range req.Domains {
			info := dns01.GetChallengeInfo(strings.TrimPrefix(domain, "*."), "")
			names = append(names, strings.ToLower(strings.TrimSuffix(info.EffectiveFQDN, ".")))
		}
		if err = handler.out.Encode(issueEvent{Challenges: names}); err != nil {
			return nil, err
		}
		var ack bool
		if err = handler.in.Decode(&ack); err != nil {
			return nil, err
		}
		err = client.Challenge.SetDNS01Provider(p)
	}
	if err != nil {
		return nil, err
	}
	return client.Certificate.Obtain(certificate.ObtainRequest{Domains: req.Domains, Bundle: true})
}
