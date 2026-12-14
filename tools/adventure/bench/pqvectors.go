package bench

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"

	"gitlab.okg.com/wallet-sign-core/go-parent-sdk/crypto/mldsa"
	"gitlab.okg.com/wallet-sign-core/go-parent-sdk/crypto/slhdsa"
)

// Signed test vectors for the precompile bench, produced with go-parent-sdk (vendored as the
// third_party/go-parent-sdk submodule). Keys are derived from the vector index, so the output is
// reproducible. The vectors hold only public data: public key, digest and signature.

// maxSLHDSAVectors is the number of distinct keys: they are derived from one seed byte, the same
// scheme the Rust cross-check tool (crates/xlayer-pq-vectors) uses.
const maxSLHDSAVectors = 256

// pqDigest is the 32-byte message signed by vector i: index(8B, big endian) ++ "xlayerPQ" ++ zeros.
func pqDigest(i int) []byte {
	d := make([]byte, 32)
	binary.BigEndian.PutUint64(d, uint64(i))
	copy(d[8:], "xlayerPQ")
	return d
}

// mldsaSeed matches the Rust tool: index (8 bytes, big endian) followed by 24 zero bytes.
// These are public, deliberately insecure test seeds; never use them for real keys.
func mldsaSeed(i int) []byte {
	seed := make([]byte, mldsa.SeedSize)
	binary.BigEndian.PutUint64(seed, uint64(i))
	return seed
}

func mldsaVector(i int) (pqVectorJSON, error) {
	keys, err := mldsa.GenerateKeyFromSeed(mldsa.Algorithm65, mldsaSeed(i))
	if err != nil {
		return pqVectorJSON{}, err
	}
	digest := pqDigest(i)
	sig, err := keys.SignDeterministic(mldsa.Algorithm65, digest, nil)
	if err != nil {
		return pqVectorJSON{}, err
	}
	pk := keys.PublicKey()
	if !mldsa.Verify(mldsa.Algorithm65, pk, digest, nil, sig) {
		return pqVectorJSON{}, fmt.Errorf("vector %d failed self-verification", i)
	}
	return encodeVector(pk, digest, sig), nil
}

// slhdsaSeed matches the Rust tool: SK.seed=[b;16], SK.prf=[b^0x55;16], PK.seed=[b^0xaa;16].
func slhdsaSeed(i int) []byte {
	b := byte(i)
	return bytes.Join([][]byte{
		bytes.Repeat([]byte{b}, 16),
		bytes.Repeat([]byte{b ^ 0x55}, 16),
		bytes.Repeat([]byte{b ^ 0xaa}, 16),
	}, nil)
}

func slhdsaVector(i int) (pqVectorJSON, error) {
	keys, err := slhdsa.GenerateKeyFromSeed(slhdsa.AlgorithmSHA2128s, slhdsaSeed(i))
	if err != nil {
		return pqVectorJSON{}, err
	}
	digest := pqDigest(i)
	sig, err := keys.SignDeterministic(slhdsa.AlgorithmSHA2128s, digest, nil)
	if err != nil {
		return pqVectorJSON{}, err
	}
	pk := keys.PublicKey()
	if !slhdsa.Verify(slhdsa.AlgorithmSHA2128s, pk, digest, nil, sig) {
		return pqVectorJSON{}, fmt.Errorf("vector %d failed self-verification", i)
	}
	return encodeVector(pk, digest, sig), nil
}

func encodeVector(pk, digest, sig []byte) pqVectorJSON {
	return pqVectorJSON{
		PK:     "0x" + hex.EncodeToString(pk),
		Digest: "0x" + hex.EncodeToString(digest),
		Sig:    "0x" + hex.EncodeToString(sig),
	}
}

// GeneratePQVectors signs `count` vectors for the scheme and writes them to out
// (default testdata/pq-vectors-<scheme>.json). Every vector is verified before it is written.
func GeneratePQVectors(schemeFlag string, count int, out string) error {
	scheme, err := resolveScheme(schemeFlag)
	if err != nil {
		return err
	}
	if count <= 0 {
		return fmt.Errorf("count must be positive, got %d", count)
	}
	sign := mldsaVector
	if scheme == SchemeSLHDSA {
		if count > maxSLHDSAVectors {
			return fmt.Errorf("slh-dsa supports at most %d vectors, got %d", maxSLHDSAVectors, count)
		}
		sign = slhdsaVector
	}
	if out == "" {
		out = fmt.Sprintf(pqVectorsPattern, scheme)
	}
	file := pqVectorFile{Scheme: scheme, Vectors: make([]pqVectorJSON, count)}
	for i := range file.Vectors {
		if file.Vectors[i], err = sign(i); err != nil {
			return err
		}
	}
	bs, err := json.Marshal(file)
	if err != nil {
		return err
	}
	if err := os.WriteFile(out, bs, 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %d %s vectors to %s\n", count, scheme, out)
	return nil
}
