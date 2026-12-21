package bench

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"golang.org/x/crypto/hkdf"
)

const (
	accountHeader = "{encrypted_adventure_1952_v1}"
	saltSize      = 32
	nonceSize     = 12
	scalarSize    = 32
)

// OpenSSL supplies the independent secp256k1 scalars in one invocation.
// No RPC endpoint or signing material is inherited by the subprocess.
func openSSLRandom(ctx context.Context, n int) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/openssl", "rand", strconv.Itoa(n))
	cmd.Env = []string{}
	b, err := cmd.Output()
	if err != nil || len(b) != n {
		clear(b)
		return nil, errors.New("OpenSSL rand failed; install OpenSSL before stability-init")
	}
	return b, nil
}

func accountCipher(owner *stabilityAccount, salt []byte) (cipher.AEAD, error) {
	secret := crypto.FromECDSA(owner.key)
	defer clear(secret)
	key := make([]byte, 32)
	defer clear(key)
	if _, err := io.ReadFull(hkdf.New(sha256.New, secret, salt, []byte(accountHeader)), key); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func decodeAccounts(raw []byte, owner common.Address) ([]*stabilityAccount, error) {
	seen := map[common.Address]bool{owner: true}
	accounts := make([]*stabilityAccount, 0, len(raw)/scalarSize)
	for len(raw) >= scalarSize {
		key, err := crypto.ToECDSA(raw[:scalarSize])
		if err != nil {
			return nil, errors.New("invalid generated account")
		}
		addr := crypto.PubkeyToAddress(key.PublicKey)
		if seen[addr] {
			return nil, errors.New("duplicate generated account or deployer")
		}
		seen[addr] = true
		accounts = append(accounts, &stabilityAccount{key: key, address: addr, balance: new(big.Int), tokenBalance: new(big.Int)})
		raw = raw[scalarSize:]
	}
	return accounts, nil
}

// The encrypted cache must be durable before any funding transaction. Publish
// without replacing an existing file, including one created by another process.
func saveAccounts(path string, sealed []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".mixed-accounts-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(sealed)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Link(f.Name(), path); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

// Only init may create a cache. Bind ciphertext to the selected half-open
// range so an offset change cannot silently reassign funded accounts.
func mixedAccounts(ctx context.Context, manifest string, owner *stabilityAccount, start, end int, create bool) ([]*stabilityAccount, error) {
	if start < 0 || end-start < 2 || end-start > 100000 {
		return nil, errors.New("generated account selection must contain 2..100000 accounts")
	}
	path := manifest + ".accounts.enc"
	aad := []byte(fmt.Sprintf("%s:%d:%d", accountHeader, start, end))
	size := (end - start) * scalarSize
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if !create {
			return nil, errors.New("missing encrypted accounts; run stability-init or restore the original cache")
		}
		if err := createAccountCache(ctx, manifest, path, owner, size, aad); err != nil {
			return nil, err
		}
		return mixedAccounts(ctx, manifest, owner, start, end, false)
	}
	if err != nil {
		return nil, err
	}
	offset := len(accountHeader)
	if !bytes.HasPrefix(data, []byte(accountHeader)) || len(data) < offset+saltSize+nonceSize {
		return nil, errors.New("invalid encrypted account cache")
	}
	aead, err := accountCipher(owner, data[offset:offset+saltSize])
	if err != nil {
		return nil, err
	}
	offset += saltSize
	raw, err := aead.Open(nil, data[offset:offset+nonceSize], data[offset+nonceSize:], aad)
	defer clear(raw)
	if err != nil || len(raw) != size {
		return nil, errors.New("cannot unlock account cache; check original rich account, accountOffset and cache integrity")
	}
	return decodeAccounts(raw, owner.address)
}

func createAccountCache(ctx context.Context, manifest, path string, owner *stabilityAccount, size int, aad []byte) error {
	for _, p := range []string{manifest, manifest + ".pending", path} {
		if _, e := os.Lstat(p); !os.IsNotExist(e) {
			return errors.New("existing deployment or cache detected; restore original accounts or select accountSource=environment for legacy deployments")
		}
	}
	random, e := openSSLRandom(ctx, saltSize+nonceSize+size)
	if e != nil {
		return e
	}
	defer clear(random)
	salt, nonce, raw := random[:saltSize], random[saltSize:saltSize+nonceSize], random[saltSize+nonceSize:]
	if _, e = decodeAccounts(raw, owner.address); e != nil {
		return e
	}
	aead, e := accountCipher(owner, salt)
	if e != nil {
		return e
	}
	header := append([]byte(accountHeader), random[:saltSize+nonceSize]...)
	if e = saveAccounts(path, aead.Seal(header, nonce, raw, aad)); e != nil {
		return e
	}
	return nil
}
