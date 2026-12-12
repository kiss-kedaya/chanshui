package api

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/history"
)

const (
	sealStateKey    = "seal_key_v1"
	sealRotateEvery = 24 * time.Hour
)

type sealer struct {
	mu        sync.RWMutex
	store     *history.Store
	key       *rsa.PrivateKey
	prev      *rsa.PrivateKey
	rotatedAt time.Time
}

type persistedSealState struct {
	CurrentPEM string `json:"current_pem"`
	PrevPEM    string `json:"prev_pem,omitempty"`
	RotatedAt  int64  `json:"rotated_at"`
}

type envelope struct {
	V  int    `json:"v"`
	EK string `json:"ek"`
	IV string `json:"iv"`
	CT string `json:"ct"`
}

var (
	errNotSealed = errors.New("plain")
	errSeal      = errors.New("bad seal")
)

func newSealer() (*sealer, error) {
	return newSealerWithStore(nil)
}

func newSealerWithStore(store *history.Store) (*sealer, error) {
	now := time.Now()
	if store != nil {
		if cur, prev, rotatedAt, ok := loadPersistedSeal(store); ok {
			s := &sealer{store: store, key: cur, prev: prev, rotatedAt: rotatedAt}
			if now.Sub(rotatedAt) >= sealRotateEvery {
				_ = s.rotateLocked(now)
			}
			return s, nil
		}
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	s := &sealer{store: store, key: key, rotatedAt: now}
	if store != nil {
		_ = s.saveLocked()
	}
	return s, nil
}

func encodeRSAPrivateKeyPEM(k *rsa.PrivateKey) string {
	if k == nil {
		return ""
	}
	return string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(k),
	}))
}

func parseRSAPrivateKeyPEM(raw string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		return nil, errors.New("invalid PEM")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	anyKey, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	k, ok := anyKey.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("not an RSA private key")
	}
	return k, nil
}

func loadPersistedSeal(store *history.Store) (cur, prev *rsa.PrivateKey, rotatedAt time.Time, ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	raw, err := store.LoadRuntimeState(ctx, sealStateKey)
	cancel()
	if err != nil || len(raw) == 0 {
		return nil, nil, time.Time{}, false
	}
	var st persistedSealState
	if json.Unmarshal(raw, &st) != nil || st.CurrentPEM == "" {
		return nil, nil, time.Time{}, false
	}
	cur, err = parseRSAPrivateKeyPEM(st.CurrentPEM)
	if err != nil {
		return nil, nil, time.Time{}, false
	}
	if st.PrevPEM != "" {
		if pk, err := parseRSAPrivateKeyPEM(st.PrevPEM); err == nil {
			prev = pk
		}
	}
	if st.RotatedAt > 0 {
		rotatedAt = time.Unix(st.RotatedAt, 0)
	} else {
		rotatedAt = time.Now()
	}
	return cur, prev, rotatedAt, true
}

func (s *sealer) saveLocked() error {
	if s.store == nil || s.key == nil {
		return nil
	}
	st := persistedSealState{
		CurrentPEM: encodeRSAPrivateKeyPEM(s.key),
		PrevPEM:    encodeRSAPrivateKeyPEM(s.prev),
		RotatedAt:  s.rotatedAt.Unix(),
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.store.SaveRuntimeState(ctx, sealStateKey, raw)
}

func (s *sealer) rotateLocked(now time.Time) error {
	next, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	s.prev = s.key
	s.key = next
	s.rotatedAt = now
	return s.saveLocked()
}

func (s *sealer) maybeRotate() {
	now := time.Now()
	s.mu.RLock()
	need := now.Sub(s.rotatedAt) >= sealRotateEvery
	s.mu.RUnlock()
	if !need {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.Sub(s.rotatedAt) < sealRotateEvery {
		return
	}
	// If another blue-green instance already rotated in SQLite, adopt its key.
	if s.store != nil {
		if cur, prev, rotatedAt, ok := loadPersistedSeal(s.store); ok && now.Sub(rotatedAt) < sealRotateEvery {
			s.key = cur
			s.prev = prev
			s.rotatedAt = rotatedAt
			return
		}
	}
	_ = s.rotateLocked(now)
}

func (s *sealer) reloadFromStore() (*rsa.PrivateKey, *rsa.PrivateKey, bool) {
	if s.store == nil {
		return nil, nil, false
	}
	cur, prev, rotatedAt, ok := loadPersistedSeal(s.store)
	if !ok {
		return nil, nil, false
	}
	s.mu.Lock()
	s.key = cur
	s.prev = prev
	s.rotatedAt = rotatedAt
	s.mu.Unlock()
	return cur, prev, true
}

func (s *sealer) spki() (string, error) {
	s.maybeRotate()
	s.mu.RLock()
	pub := &s.key.PublicKey
	s.mu.RUnlock()
	raw, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

func decryptOAEPWithKeys(ek []byte, keys ...*rsa.PrivateKey) ([]byte, error) {
	for _, k := range keys {
		if k == nil {
			continue
		}
		aesKey, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, k, ek, nil)
		if err == nil && len(aesKey) == 32 {
			return aesKey, nil
		}
	}
	return nil, errSeal
}

func (s *sealer) open(raw []byte) ([]byte, error) {
	var env envelope
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil || env.V != 1 || env.EK == "" || env.IV == "" || env.CT == "" {
		return nil, errNotSealed
	}
	if dec.Decode(new(any)) != io.EOF {
		return nil, errNotSealed
	}
	ek, e1 := base64.StdEncoding.DecodeString(env.EK)
	iv, e2 := base64.StdEncoding.DecodeString(env.IV)
	ct, e3 := base64.StdEncoding.DecodeString(env.CT)
	if e1 != nil || e2 != nil || e3 != nil {
		return nil, errSeal
	}
	s.mu.RLock()
	cur, prev := s.key, s.prev
	s.mu.RUnlock()
	aesKey, err := decryptOAEPWithKeys(ek, cur, prev)
	if err != nil {
		if rCur, rPrev, ok := s.reloadFromStore(); ok {
			aesKey, err = decryptOAEPWithKeys(ek, rCur, rPrev)
		}
	}
	if err != nil || len(aesKey) != 32 {
		return nil, errSeal
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, errSeal
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errSeal
	}
	plain, err := gcm.Open(nil, iv, ct, nil)
	if err != nil || len(plain) > 64<<10 {
		return nil, errSeal
	}
	return plain, nil
}

func (s *sealer) seal(v any) ([]byte, error) {
	plain, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	aesKey := make([]byte, 32)
	iv := make([]byte, 12)
	if _, err = rand.Read(aesKey); err != nil {
		return nil, err
	}
	if _, err = rand.Read(iv); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	pub := &s.key.PublicKey
	s.mu.RUnlock()
	wrapped, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, pub, aesKey, nil)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope{V: 1, EK: base64.StdEncoding.EncodeToString(wrapped), IV: base64.StdEncoding.EncodeToString(iv), CT: base64.StdEncoding.EncodeToString(gcm.Seal(nil, iv, plain, nil))})
}

func (s *Server) sealKey(w http.ResponseWriter, r *http.Request) {
	spki, err := s.keys.spki()
	if err != nil {
		reply(w, 500, map[string]string{"error": "加密通道未就绪"})
		return
	}
	reply(w, 200, map[string]string{"alg": "RSA-OAEP-256+A256GCM", "spki": spki})
}

func (s *Server) readJSON(w http.ResponseWriter, r *http.Request, v any, requireSeal, strict bool) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		reply(w, 415, map[string]string{"error": "请求必须是 JSON"})
		return false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 96<<10))
	if err != nil {
		reply(w, 400, map[string]string{"error": "请求 JSON 或字段无效"})
		return false
	}
	plain, err := s.keys.open(raw)
	if err != nil {
		if requireSeal || !errors.Is(err, errNotSealed) {
			msg := "请求必须加密后提交"
			if errors.Is(err, errSeal) {
				msg = "加密密钥已更新，请重试"
			}
			reply(w, 400, map[string]string{"error": msg})
			return false
		}
		plain = raw
	}
	dec := json.NewDecoder(bytes.NewReader(plain))
	if strict {
		dec.DisallowUnknownFields()
	}
	if err = dec.Decode(v); err != nil {
		reply(w, 400, map[string]string{"error": "请求 JSON 或字段无效"})
		return false
	}
	if dec.Decode(new(any)) != io.EOF {
		reply(w, 400, map[string]string{"error": "只允许一个 JSON 对象"})
		return false
	}
	return true
}
