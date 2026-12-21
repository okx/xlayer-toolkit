package bench

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

func fakeVector(scheme string) pqVector {
	s := pqSchemeSizes[scheme]
	return pqVector{
		pk:     bytes.Repeat([]byte{0xa1}, s.pk),
		digest: bytes.Repeat([]byte{0xd1}, 32),
		sig:    bytes.Repeat([]byte{0x51}, s.sig),
	}
}

// The two precompiles take their fields in different orders; getting this wrong makes every
// verification fail silently (the precompile just returns 0).
func TestPrecompileInputLayout(t *testing.T) {
	v := fakeVector(SchemeMLDSA)
	in := precompileInput(SchemeMLDSA, v)
	if len(in) != 1952+3309+32 {
		t.Fatalf("ml-dsa input len = %d", len(in))
	}
	if !bytes.Equal(in[:1952], v.pk) || !bytes.Equal(in[1952:1952+3309], v.sig) || !bytes.Equal(in[1952+3309:], v.digest) {
		t.Fatal("ml-dsa layout must be pk ++ sig ++ msg")
	}

	v = fakeVector(SchemeSLHDSA)
	in = precompileInput(SchemeSLHDSA, v)
	if len(in) != 32+32+7856 {
		t.Fatalf("slh-dsa input len = %d", len(in))
	}
	if !bytes.Equal(in[:32], v.pk) || !bytes.Equal(in[32:64], v.digest) || !bytes.Equal(in[64:], v.sig) {
		t.Fatal("slh-dsa layout must be pk ++ msg ++ sig")
	}
}

func TestTamperChangesOnlySignature(t *testing.T) {
	v := fakeVector(SchemeSLHDSA)
	bad := tamper(v)
	if bytes.Equal(bad.sig, v.sig) {
		t.Fatal("signature unchanged")
	}
	if !bytes.Equal(bad.pk, v.pk) || !bytes.Equal(bad.digest, v.digest) || len(bad.sig) != len(v.sig) {
		t.Fatal("tamper must only flip signature bytes")
	}
	if v.sig[len(v.sig)/2] != 0x51 {
		t.Fatal("tamper mutated the original")
	}
}

func TestResolveScheme(t *testing.T) {
	for _, ok := range []string{SchemeMLDSA, SchemeSLHDSA} {
		if got, err := resolveScheme(ok); err != nil || got != ok {
			t.Fatalf("resolveScheme(%q) = %q, %v", ok, got, err)
		}
	}
	if _, err := resolveScheme("dilithium"); err == nil {
		t.Fatal("unknown scheme accepted")
	}
	if _, err := resolveScheme(""); err == nil {
		t.Fatal("empty scheme with empty config accepted")
	}
}

func TestPQAccountABIPacks(t *testing.T) {
	pqABI, err := abi.JSON(strings.NewReader(PQAccountABI))
	if err != nil {
		t.Fatal(err)
	}
	for _, scheme := range []string{SchemeMLDSA, SchemeSLHDSA} {
		vector := fakeVector(scheme)
		data, err := packExecute(pqABI, scheme, 3, vector)
		if err != nil {
			t.Fatalf("%s: %v", scheme, err)
		}
		if want := pqABI.Methods[executeMethod(scheme)].ID; !bytes.Equal(data[:4], want) {
			t.Fatalf("%s: wrong selector", scheme)
		}
		assertMethodSelector(t, data, executeMethod(scheme)+"(uint256,bytes32,bytes,bytes)")
		args, err := pqABI.Methods[executeMethod(scheme)].Inputs.Unpack(data[4:])
		if err != nil {
			t.Fatal(err)
		}
		digest := args[1].([32]byte)
		if args[0].(*big.Int).Int64() != 3 || !bytes.Equal(digest[:], vector.digest) ||
			!bytes.Equal(args[2].([]byte), vector.pk) || !bytes.Equal(args[3].([]byte), vector.sig) {
			t.Fatalf("%s: calldata must contain id, digest, full public key and signature", scheme)
		}
		wantLen := 5476
		if scheme == SchemeSLHDSA {
			wantLen = 8100
		}
		if len(data) != wantLen {
			t.Fatalf("%s: calldata length = %d, want %d", scheme, len(data), wantLen)
		}
	}
	if _, err := pqABI.Pack("register", big.NewInt(0), []byte{1}); err != nil {
		t.Fatal(err)
	}
	if _, err := hex.DecodeString(PQAccountByteCodeBinHex); err != nil {
		t.Fatalf("bytecode is not hex: %v", err)
	}
}

func TestLoadPQArtifactRejectsLegacyContract(t *testing.T) {
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previous); err != nil {
			t.Error(err)
		}
	})
	if err := os.MkdirAll(filepath.Dir(pqAccountArtifacts), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"", "storage", pqCalldataFormat} {
		data := fmt.Sprintf(`{"format":%q,"scheme":"ml-dsa","keys":16,"gasLimit":300000}`, format)
		if err := os.WriteFile(pqAccountArtifacts, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		art, err := loadPQArtifact()
		if format == pqCalldataFormat {
			if err != nil || art.Format != format {
				t.Fatalf("current artifact rejected: %+v, %v", art, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "re-run precompile-init") {
			t.Fatalf("legacy format %q did not request a fresh deployment: %v", format, err)
		}
	}
}
