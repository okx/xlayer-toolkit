//! Generates deterministic post-quantum signature vectors for `tools/adventure`'s precompile bench.
//!
//! Usage: `xlayer-pq-vectors <ml-dsa|slh-dsa> <count> <out.json>`
//!
//! Each vector is a fresh keypair (derived from its index) signing a 32-byte digest with an empty
//! FIPS context, matching the XLayer precompiles. The output holds only public data: the public
//! key, the digest and the signature, all `0x`-prefixed hex.

use libcrux_ml_dsa::ml_dsa_65::{MLDSA65Signature, MLDSA65VerificationKey, portable};
use serde_json::json;
use slh_dsa::{Sha2_128s, Signature, SigningKey, VerifyingKey, signature::Keypair};
use std::{env, fs, process::ExitCode};

/// The 32-byte message signed by vector `index`.
fn digest(index: usize) -> [u8; 32] {
    let mut d = [0u8; 32];
    d[..8].copy_from_slice(&(index as u64).to_be_bytes());
    d[8..16].copy_from_slice(b"xlayerPQ");
    d
}

/// Returns `(public_key, signature)` for ML-DSA-65.
fn ml_dsa(index: usize, msg: &[u8; 32]) -> (Vec<u8>, Vec<u8>) {
    let mut seed = [0u8; 32];
    seed[..8].copy_from_slice(&(index as u64).to_be_bytes());
    let kp = portable::generate_key_pair(seed);
    let sig = portable::sign(&kp.signing_key, msg, &[], [0; 32]).expect("ml-dsa sign");
    (kp.verification_key.as_ref().to_vec(), sig.as_ref().to_vec())
}

/// Returns `(public_key, signature)` for SLH-DSA-SHA2-128s.
fn slh_dsa(index: usize, msg: &[u8; 32]) -> (Vec<u8>, Vec<u8>) {
    let b = index.to_be_bytes()[7];
    let sk = SigningKey::<Sha2_128s>::slh_keygen_internal(&[b; 16], &[b ^ 0x55; 16], &[b ^ 0xaa; 16]);
    let sig = sk.try_sign_with_context(msg, &[], None).expect("slh-dsa sign");
    (sk.verifying_key().to_vec(), sig.to_vec())
}

/// Verifies a vector with the same verifier code the precompile uses.
fn self_check(scheme: &str, pk: &[u8], msg: &[u8; 32], sig: &[u8]) -> bool {
    if scheme == "ml-dsa" {
        let (Ok(pk), Ok(sig)) = (<[u8; 1952]>::try_from(pk), <[u8; 3309]>::try_from(sig)) else {
            return false;
        };
        portable::verify(&MLDSA65VerificationKey::new(pk), msg, &[], &MLDSA65Signature::new(sig))
            .is_ok()
    } else {
        let Ok(vk) = VerifyingKey::<Sha2_128s>::try_from(pk) else { return false };
        let Ok(sig) = Signature::<Sha2_128s>::try_from(sig) else { return false };
        vk.try_verify_with_context(msg, &[], &sig).is_ok()
    }
}

/// Verifies every vector in `path` with the precompile's verifier code. Used to cross-check
/// vectors produced by other implementations (e.g. a Go SDK).
fn verify_file(scheme: &str, path: &str) -> ExitCode {
    let unhex = |v: &serde_json::Value| {
        hex::decode(v.as_str().unwrap_or_default().trim_start_matches("0x")).unwrap_or_default()
    };
    let Ok(data) = fs::read(path) else {
        eprintln!("cannot read {path}");
        return ExitCode::from(2);
    };
    let Ok(doc) = serde_json::from_slice::<serde_json::Value>(&data) else {
        eprintln!("invalid json in {path}");
        return ExitCode::from(2);
    };
    let vectors = doc["vectors"].as_array().cloned().unwrap_or_default();
    let ok = vectors
        .iter()
        .enumerate()
        .filter(|(i, v)| {
            let (pk, sig) = (unhex(&v["pk"]), unhex(&v["sig"]));
            let good = <[u8; 32]>::try_from(unhex(&v["digest"]).as_slice())
                .map(|msg| self_check(scheme, &pk, &msg, &sig))
                .unwrap_or(false);
            if !good {
                eprintln!("vector {i} FAILED verification");
            }
            good
        })
        .count();
    eprintln!("{ok}/{} {scheme} vectors verified", vectors.len());
    if ok == vectors.len() && ok > 0 { ExitCode::SUCCESS } else { ExitCode::FAILURE }
}

fn main() -> ExitCode {
    let args: Vec<String> = env::args().collect();
    if args.len() == 4 && args[1] == "verify" {
        return verify_file(&args[2], &args[3]);
    }
    if args.len() != 4 {
        eprintln!("usage: {} <ml-dsa|slh-dsa> <count> <out.json>", args[0]);
        return ExitCode::from(2);
    }
    let scheme = args[1].as_str();
    let Ok(count) = args[2].parse::<usize>() else {
        eprintln!("count must be an integer");
        return ExitCode::from(2);
    };
    // SLH-DSA keys are derived from one seed byte, so at most 256 distinct keys.
    if scheme == "slh-dsa" && count > 256 {
        eprintln!("slh-dsa supports at most 256 vectors");
        return ExitCode::from(2);
    }
    let sign: fn(usize, &[u8; 32]) -> (Vec<u8>, Vec<u8>) = match scheme {
        "ml-dsa" => ml_dsa,
        "slh-dsa" => slh_dsa,
        _ => {
            eprintln!("scheme must be ml-dsa or slh-dsa");
            return ExitCode::from(2);
        }
    };

    let vectors: Vec<_> = (0..count)
        .map(|i| {
            let msg = digest(i);
            let (pk, sig) = sign(i, &msg);
            assert!(self_check(scheme, &pk, &msg, &sig), "vector {i} failed self-verification");
            json!({
                "pk": format!("0x{}", hex::encode(pk)),
                "digest": format!("0x{}", hex::encode(msg)),
                "sig": format!("0x{}", hex::encode(sig)),
            })
        })
        .collect();
    let out = json!({ "scheme": scheme, "vectors": vectors });
    fs::write(&args[3], serde_json::to_string(&out).expect("json")).expect("write output");
    eprintln!("wrote {count} {scheme} vectors to {}", args[3]);
    ExitCode::SUCCESS
}
