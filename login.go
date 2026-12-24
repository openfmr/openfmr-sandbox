package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"net/http"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// login is the OpenID Connect server that OpenFMR trusts for every space. It has no way to ask
// for a token: those only come with a new space. The key lives only as long as the program.
type login struct {
	url string
	key jose.JSONWebKey
}

func newLogin(url string) (*login, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return &login{url, jose.JSONWebKey{Key: key, KeyID: rand.Text(), Algorithm: string(jose.ES256), Use: "sig"}}, nil
}

// token opens one space, which is its audience, until it ends.
func (l *login) token(space, subject string, ends time.Time) (string, error) {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: l.key}, nil)
	if err != nil {
		return "", err
	}
	return jwt.Signed(signer).Claims(map[string]any{
		"iss": l.url, "aud": space, "sub": subject, "client_id": "sandbox",
		"iat": time.Now().Unix(), "exp": ends.Unix(), "scope": "system/*.cruds",
	}).Serialize()
}

// configuration and keys are what OpenFMR downloads to check tokens.
func (l *login) configuration(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusOK, map[string]any{
		"issuer": l.url, "jwks_uri": l.url + "/keys",
		"authorization_endpoint": l.url + "/unsupported", "token_endpoint": l.url + "/unsupported",
		"response_types_supported":              []string{"token"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{string(jose.ES256)},
	})
}

func (l *login) keys(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{l.key.Public()}})
}
