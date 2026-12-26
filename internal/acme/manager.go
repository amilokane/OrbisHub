package acme

import (
	"cmp"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-acme/lego/v4/challenge"
	"github.com/go-acme/lego/v4/providers/dns/alidns"
	"github.com/go-acme/lego/v4/providers/dns/cloudflare"
	"github.com/go-acme/lego/v4/providers/dns/dnspod"
	"github.com/go-acme/lego/v4/registration"
	local "github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/model"
)

type HTTP01ChallengeHandler struct{ tokens sync.Map }

func (h *HTTP01ChallengeHandler) Present(domain, token, key string) error {
	h.tokens.Store(token, key)
	return nil
}
func (h *HTTP01ChallengeHandler) CleanUp(domain, token, key string) error {
	h.tokens.Delete(token)
	return nil
}
func (h *HTTP01ChallengeHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.URL.Path, "/.well-known/acme-challenge/")
	v, found := h.tokens.Load(token)
	if !ok || !found {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	w.Write([]byte(v.(string)))
}

type Issuer interface {
	Issue(context.Context, *model.Certificate) error
}
type LegoIssuer struct {
	HTTP01ChallengeHandler
	dataDir    string
	mu         sync.Mutex
	accounts   map[string]*ecdsa.PrivateKey
	challenges map[string]chan struct{}
}

func (i *LegoIssuer) reserveChallenges(ctx context.Context, names []string) (func(), error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		i.mu.Lock()
		var busy chan struct{}
		for _, name := range names {
			if busy = i.challenges[name]; busy != nil {
				break
			}
		}
		if busy == nil {
			if i.challenges == nil {
				i.challenges = make(map[string]chan struct{})
			}
			done := make(chan struct{})
			for _, name := range names {
				i.challenges[name] = done
			}
			i.mu.Unlock()
			return func() {
				i.mu.Lock()
				defer i.mu.Unlock()
				for _, name := range names {
					delete(i.challenges, name)
				}
				close(done)
			}, nil
		}
		i.mu.Unlock()
		select {
		case <-busy:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func NewLegoIssuer(dataDir string) *LegoIssuer {
	return &LegoIssuer{dataDir: dataDir}
}

type account struct {
	email string
	key   crypto.PrivateKey
	reg   *registration.Resource
}

func (a *account) GetEmail() string                        { return a.email }
func (a *account) GetPrivateKey() crypto.PrivateKey        { return a.key }
func (a *account) GetRegistration() *registration.Resource { return a.reg }
func (i *LegoIssuer) accountKey(email string) (*ecdsa.PrivateKey, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	email = strings.ToLower(strings.TrimSpace(email))
	if key := i.accounts[email]; key != nil {
		return key, nil
	}
	var key *ecdsa.PrivateKey
	var err error
	if i.dataDir == "" {
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	} else {
		sum := sha256.Sum256([]byte(email))
		path := filepath.Join(i.dataDir, "acme-accounts", hex.EncodeToString(sum[:16])+".key")
		key, err = loadAccountKey(path)
		if errors.Is(err, os.ErrNotExist) {
			key, err = createAccountKey(path)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("ACME account key: %w", err)
	}
	if i.accounts == nil {
		i.accounts = make(map[string]*ecdsa.PrivateKey)
	}
	i.accounts[email] = key
	return key, nil
}

func loadAccountKey(path string) (*ecdsa.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("invalid account key PEM")
	}
	return x509.ParseECPrivateKey(block.Bytes)
}

func createAccountKey(path string) (*ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, "acct-*.tmp")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	err = pem.Encode(tmp, &pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	if err == nil {
		err = tmp.Sync()
	}
	if err := errors.Join(err, tmp.Close()); err != nil {
		return nil, err
	}
	// Publish a complete key without overwriting another issuer's account.
	if err := os.Link(tmp.Name(), path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return loadAccountKey(path)
		}
		return nil, err
	}
	return key, nil
}
func dnsProvider(kind, raw string) (challenge.Provider, error) {
	var d map[string]string
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return nil, err
	}
	if kind == "dns-01" {
		kind = d["provider"]
	}
	switch kind {
	case "cloudflare":
		c := cloudflare.NewDefaultConfig()
		c.AuthToken = cmp.Or(d["api_token"], d["CF_DNS_API_TOKEN"])
		c.ZoneToken = d["zone_token"]
		return cloudflare.NewDNSProviderConfig(c)
	case "alidns":
		c := alidns.NewDefaultConfig()
		c.APIKey = cmp.Or(d["access_key_id"], d["ALICLOUD_ACCESS_KEY"])
		c.SecretKey = cmp.Or(d["access_key_secret"], d["ALICLOUD_SECRET_KEY"])
		return alidns.NewDNSProviderConfig(c)
	case "dnspod":
		c := dnspod.NewDefaultConfig()
		c.LoginToken = cmp.Or(d["login_token"], d["DNSPOD_API_KEY"])
		return dnspod.NewDNSProviderConfig(c)
	case "porkbun":
		return newPorkbunProvider(cmp.Or(d["api_key"], d["PORKBUN_API_KEY"]), cmp.Or(d["secret_api_key"], d["PORKBUN_SECRET_API_KEY"]))
	case "desec":
		return newDESECProvider(cmp.Or(d["api_token"], d["DESEC_TOKEN"]))
	}
	return nil, errors.New("unsupported DNS provider")
}
func (i *LegoIssuer) Issue(ctx context.Context, c *model.Certificate) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch c.Provider {
	case "manual":
	case "self_signed":
		cert, key, e := local.SelfSigned(c.Domain, 365*24*time.Hour, c.SANDomains...)
		if e != nil {
			return e
		}
		c.CertPEM, c.KeyPEM = string(cert), string(key)
	case "acme":
		cert, key, e := i.obtain(ctx, c)
		if e != nil {
			return e
		}
		c.CertPEM, c.KeyPEM = cert, key
	default:
		return errors.New("unsupported certificate provider")
	}
	pair, e := tls.X509KeyPair([]byte(c.CertPEM), []byte(c.KeyPEM))
	if e != nil {
		return errors.New("invalid certificate/key pair")
	}
	leaf, e := x509.ParseCertificate(pair.Certificate[0])
	if e != nil {
		return e
	}
	now := time.Now()
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return errors.New("certificate is outside its validity period")
	}
	for _, name := range append([]string{c.Domain}, c.SANDomains...) {
		if strings.HasPrefix(name, "*.") && slices.ContainsFunc(leaf.DNSNames, func(s string) bool { return strings.EqualFold(s, name) }) {
			continue
		}
		if err := leaf.VerifyHostname(name); err != nil {
			return fmt.Errorf("certificate does not cover %q", name)
		}
	}
	c.NotAfter = leaf.NotAfter.Unix()
	return nil
}
