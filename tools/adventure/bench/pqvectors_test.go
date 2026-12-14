package bench

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"gitlab.okg.com/wallet-sign-core/go-parent-sdk/crypto/mldsa"
	"gitlab.okg.com/wallet-sign-core/go-parent-sdk/crypto/slhdsa"
)

func generate(t *testing.T, scheme string, count int) (string, pqVectorFile) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "vectors.json")
	if err := GeneratePQVectors(scheme, count, out); err != nil {
		t.Fatalf("GeneratePQVectors(%s, %d): %v", scheme, count, err)
	}
	bs, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var file pqVectorFile
	if err := json.Unmarshal(bs, &file); err != nil {
		t.Fatal(err)
	}
	return out, file
}

func TestGeneratePQVectorsProducesVerifiableVectorsOfPrecompileSize(t *testing.T) {
	verifiers := map[string]func(pk, digest, sig []byte) bool{
		SchemeMLDSA: func(pk, digest, sig []byte) bool {
			return mldsa.Verify(mldsa.Algorithm65, pk, digest, nil, sig)
		},
		SchemeSLHDSA: func(pk, digest, sig []byte) bool {
			return slhdsa.Verify(slhdsa.AlgorithmSHA2128s, pk, digest, nil, sig)
		},
	}
	for scheme, verify := range verifiers {
		t.Run(scheme, func(t *testing.T) {
			_, file := generate(t, scheme, 3)
			if file.Scheme != scheme || len(file.Vectors) != 3 {
				t.Fatalf("got scheme %q with %d vectors", file.Scheme, len(file.Vectors))
			}
			sizes := pqSchemeSizes[scheme]
			seen := map[string]bool{}
			for i, raw := range file.Vectors {
				pk, _ := decodeHex(raw.PK)
				digest, _ := decodeHex(raw.Digest)
				sig, _ := decodeHex(raw.Sig)
				if len(pk) != sizes.pk || len(sig) != sizes.sig || len(digest) != 32 {
					t.Fatalf("vector %d has sizes pk=%d sig=%d digest=%d", i, len(pk), len(sig), len(digest))
				}
				if !verify(pk, digest, sig) {
					t.Errorf("vector %d does not verify", i)
				}
				if seen[raw.PK] {
					t.Errorf("vector %d reuses a public key", i)
				}
				seen[raw.PK] = true
			}
		})
	}
}

func TestGeneratePQVectorsPublicKeysAreReproducible(t *testing.T) {
	for _, scheme := range []string{SchemeMLDSA, SchemeSLHDSA} {
		_, first := generate(t, scheme, 2)
		_, second := generate(t, scheme, 2)
		for i := range first.Vectors {
			if first.Vectors[i].PK != second.Vectors[i].PK || first.Vectors[i].Digest != second.Vectors[i].Digest {
				t.Errorf("%s vector %d differs between runs", scheme, i)
			}
		}
	}
}

func TestGeneratePQVectorsSLHDSAMatchesXLayerRustToolKeys(t *testing.T) {
	// Vector 0 uses seed bytes b=0: SK.seed=[0;16], SK.prf=[0x55;16], PK.seed=[0xaa;16].
	want := bytes.Join([][]byte{bytes.Repeat([]byte{0}, 16), bytes.Repeat([]byte{0x55}, 16), bytes.Repeat([]byte{0xaa}, 16)}, nil)
	if !bytes.Equal(slhdsaSeed(0), want) {
		t.Fatalf("slhdsaSeed(0) = %x, want %x", slhdsaSeed(0), want)
	}
}

func TestGeneratePQVectorsFeedsLoadPQVectors(t *testing.T) {
	dir := t.TempDir()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "testdata"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(cwd) })
	if err := GeneratePQVectors(SchemeSLHDSA, 2, ""); err != nil {
		t.Fatal(err)
	}
	vectors, err := loadPQVectors(SchemeSLHDSA)
	if err != nil || len(vectors) != 2 {
		t.Fatalf("loadPQVectors: %d vectors, err=%v", len(vectors), err)
	}
}

func TestGeneratePQVectorsRejectsBadInput(t *testing.T) {
	out := filepath.Join(t.TempDir(), "v.json")
	for name, call := range map[string]func() error{
		"unknown scheme":        func() error { return GeneratePQVectors("rsa", 1, out) },
		"zero count":            func() error { return GeneratePQVectors(SchemeMLDSA, 0, out) },
		"negative count":        func() error { return GeneratePQVectors(SchemeMLDSA, -1, out) },
		"too many slh-dsa keys": func() error { return GeneratePQVectors(SchemeSLHDSA, maxSLHDSAVectors+1, out) },
	} {
		if err := call(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a rejected call still wrote an output file")
	}
}

func TestGeneratePQVectorsMLDSASeedMatchesXLayerRustTool(t *testing.T) {
	// Vector i seeds ML-DSA key generation with index(8 bytes, big endian) || 24 zero bytes.
	want := make([]byte, 32)
	want[7] = 5
	if !bytes.Equal(mldsaSeed(5), want) {
		t.Fatalf("mldsaSeed(5) = %x, want %x", mldsaSeed(5), want)
	}
}
