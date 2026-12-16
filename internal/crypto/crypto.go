package crypto

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/curve25519"
	"math/big"
	"net"
	"strconv"
	"time"
)

func RandomHex(n int) string { b := make([]byte, n); rand.Read(b); return hex.EncodeToString(b) }
func HashPassword(pass string) (string, error) {
	b, e := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.DefaultCost)
	return string(b), e
}

// dummyBcryptHash is a valid bcrypt hash (cost 10) used to equalize login
// response timing when an admin username does not exist.
const dummyBcryptHash = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

func CheckPassword(hash, pass string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pass)) == nil
}
func DummyCheckPassword(pass string) {
	_ = bcrypt.CompareHashAndPassword([]byte(dummyBcryptHash), []byte(pass))
}
func EqualConstantTime(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

type Claims struct {
	AdminID  int64  `json:"admin_id"`
	Username string `json:"username"`
	Session  string `json:"session"`
	Purpose  string `json:"purpose,omitempty"`
	jwt.RegisteredClaims
}

const PurposeTwoFAChallenge = "2fa_challenge"

// PasswordSession binds a session to the current password without exposing its hash.
func PasswordSession(secret, hash string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("admin-session/v1:" + hash))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// AdminSession binds a session to both password hash and revocable session version.
func AdminSession(secret, hash string, version int64) string {
	if version <= 1 {
		return PasswordSession(secret, hash)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("admin-session/v1:" + hash + ":v" + strconv.FormatInt(version, 10)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func IssueJWT(secret string, id int64, user, session string, ttl time.Duration) (string, error) {
	return issueToken(secret, id, user, session, "", ttl)
}

func IssueChallengeJWT(secret string, id int64, user, session string, ttl time.Duration) (string, error) {
	return issueToken(secret, id, user, session, PurposeTwoFAChallenge, ttl)
}

func issueToken(secret string, id int64, user, session, purpose string, ttl time.Duration) (string, error) {
	now := time.Now()
	return jwt.NewWithClaims(jwt.SigningMethodHS256, Claims{AdminID: id, Username: user, Session: session, Purpose: purpose,
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now.Add(-time.Minute)),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		}}).SignedString([]byte(secret))
}

func ParseJWT(secret, token string) (*Claims, error) {
	c, e := parseToken(secret, token)
	if e != nil {
		return nil, e
	}
	if c.Purpose != "" {
		return nil, errors.New("invalid token purpose")
	}
	return c, nil
}

func ParseChallengeJWT(secret, token string) (*Claims, error) {
	c, e := parseToken(secret, token)
	if e != nil {
		return nil, e
	}
	if c.Purpose != PurposeTwoFAChallenge {
		return nil, errors.New("invalid challenge token")
	}
	return c, nil
}

func parseToken(secret, token string) (*Claims, error) {
	c := new(Claims)
	_, e := jwt.ParseWithClaims(token, c, func(*jwt.Token) (any, error) { return []byte(secret), nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	return c, e
}
func RealityKeyPair() (private, public string, err error) {
	b := make([]byte, 32)
	rand.Read(b)
	pub, e := curve25519.X25519(b, curve25519.Basepoint)
	return base64.RawURLEncoding.EncodeToString(b), base64.RawURLEncoding.EncodeToString(pub), e
}
func SS2022PSK(size int) (string, error) {
	if size != 16 && size != 32 {
		return "", errors.New("invalid key size")
	}
	b := make([]byte, size)
	rand.Read(b)
	return base64.StdEncoding.EncodeToString(b), nil
}
func SelfSigned(host string, ttl time.Duration, sans ...string) (cert, key []byte, err error) {
	k, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return nil, nil, e
	}
	serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if e != nil {
		return nil, nil, e
	}
	c := x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: host}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(ttl), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	for _, host := range append([]string{host}, sans...) {
		if ip := net.ParseIP(host); ip != nil {
			c.IPAddresses = append(c.IPAddresses, ip)
		} else {
			c.DNSNames = append(c.DNSNames, host)
		}
	}
	der, e := x509.CreateCertificate(rand.Reader, &c, &c, &k.PublicKey, k)
	if e != nil {
		return nil, nil, e
	}
	d, e := x509.MarshalECPrivateKey(k)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: d}), e
}
