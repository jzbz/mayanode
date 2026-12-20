use crate::error::{to_zecerror, ZecError};
use crate::network::Network;

use std::{
    cmp::{max, min},
    str::FromStr as _,
};

use anyhow::anyhow;
use blake2b_simd::Params;

// Restore Sapling and Orchard imports
use rand::rngs::ChaCha20Rng;
use rand_core::SeedableRng;
use crate::rng::os_rng;
use secp256k1::{ecdsa::Signature, All, PublicKey, Secp256k1, SecretKey};
use serde::{Deserialize, Serialize};
use zcash_keys::{
    address::{Address, Receiver},
    encoding::AddressCodec,
};
use zcash_primitives::transaction::{
    components::orchard::bundle_version_for_branch,
    fees::{transparent, zip317, FeeRule},
    sighash::{PrecomputedSighashData, SignableInput},
    txid::to_txid,
    Authorization, Authorized, TransactionData, TxVersion, Unauthorized,
};
use zcash_transparent::{
    // Replaces zcash_primitives::legacy::Script
    address::Script,
    // Contains the new TransparentBuilder
    builder::TransparentBuilder,
    // Replaces zcash_primitives::transaction::components::transparent::Bundle
    bundle::Bundle as TransparentBundle,
    // Replaces zcash_primitives::transaction::components::OutPoint and TxOut
    bundle::{OutPoint, TxOut},
    sighash::SighashType,
    // May need the inner SignableInput later
    sighash::SignableInput as TransparentSignableInputData,
    // Replaces zcash_primitives::transaction::sighash::SIGHASH_ALL
    sighash::SIGHASH_ALL,
};
use zcash_script::script::{Code, Evaluable};

use orchard::{
    value::NoteValue, keys::OutgoingViewingKey,
    builder::BundleType, Proof,
};
use sapling::{note_encryption::Zip212Enforcement, Anchor};

use zcash_proofs::prover::LocalTxProver;

// Restored Sapling and Orchard imports
// use sapling::builder::{Builder as SaplingBuilder, BundleType as SaplingBundleType};
// use sapling::prover::LocalTxProver as SaplingLocalTxProver;
// use sapling::type_marker::Zip212Enforcement;
// use sapling::bundle::Bundle as SaplingBundle;
// use sapling::Anchor as SaplingAnchor;
// use sapling::prover::OutputInfo as SaplingOutputInfo;

use zcash_protocol::{
    consensus::{BlockHeight, BranchId},
    memo::{Memo, MemoBytes},
    value::{ZatBalance as Amount, Zatoshis}, // Use Amount alias for ZatBalance
};

use hex;
use tracing::{debug, info, warn};

// use zcash_proofs::prover::LocalTxProver;

// Sapling bundle builder & types
// use sapling::{
//     builder::{Builder as SaplingBuilder, BundleType as SaplingBundleType},
//     note_encryption::Zip212Enforcement,
//     value::NoteValue as SaplingNoteValue,
//     PaymentAddress as SaplingPaymentAddress,
// };

pub struct TxBytes {
    pub txid: String,
    pub data: Vec<u8>,
}

pub type Sighash = Vec<u8>;
pub type Sighashes = Vec<Sighash>;

#[derive(Clone, Serialize, Deserialize, Debug)]
pub struct UTXO {
    pub txid: String,
    pub height: u32,
    #[serde(rename = "outputIndex")]
    pub vout: u32,
    pub script: String,
    #[serde(rename = "satoshis")]
    pub value: u64,
}

#[derive(Clone, Serialize, Deserialize, Default, Debug)]
pub struct Output {
    pub address: String,
    pub amount: u64,
    pub memo: String,
    pub script: String,
}

#[derive(Clone, Serialize, Deserialize, Debug)]
pub struct PartialTx {
    pub height: u32,
    pub txid: Vec<u8>,
    pub inputs: Vec<UTXO>,
    pub outputs: Vec<Output>,
    pub fee: u64,
    #[serde(skip)]
    pub sighashes: Sighashes,
    pub expiry_height: u32, // 0 means never expires
    pub version: u32,       // Transaction version calculated from consensus rules
    // Consensus branch id to sign under. 0 derives it from `height` with the
    // compiled activation schedule; bifrost always passes the id its node
    // reports for `height`, so a schedule the library lacks cannot mis-sign.
    #[serde(default)]
    pub branch_id: u32,
}

pub fn build_ptx(
    vault: Vec<u8>,
    mut ptx: PartialTx,
    network: Network,
) -> Result<PartialTx, ZecError> {
    // Ensure transparent outputs carry their script hex for downstream consumers.
    populate_output_scripts(&mut ptx.outputs, network);

    let unauthed_tx = build_unauthorized_tx(vault, &ptx, network)?;

    // Calculate and set the canonical Zcash TXID (ZIP-244 for v5+).
    // Previously derived from the shielded signature_hash, which is NOT the
    // canonical transaction identifier: signature_hash and txid diverge for
    // transactions with transparent inputs, so callers that store or query the
    // ptx.txid could not correlate it with what Zcash nodes accept. Use the
    // library's to_txid over the TxIdDigester output instead.
    //
    // TxId stores the digest in internal (ZIP-244 computation) byte order;
    // every Zcash RPC surface (getrawtransaction, sendrawtransaction, vin.txid,
    // tx.txid, block scanner observations) reports the byte-reversed display
    // form. Every Go-side consumer of ptx.Txid compares against RPC-order txid
    // strings, so mirror to_hash()'s reversal on the way out (see tx.rs:406-410
    // for the inbound-side convention). The paired signer.go fix that keeps
    // shielded-recipient outbounds working under the corrected txid lives in
    // bifrost/pkg/chainclients/zcash/signer.go's persistPendingSelfChange
    // no-op (previous commit).
    let txid = zip244_txid(&unauthed_tx)?;
    let mut txid_bytes = txid.as_ref().to_vec();
    txid_bytes.reverse();
    ptx.txid = txid_bytes;

    // The build_unauthorized_tx already determined the version and included it in unauthed_tx
    let version = unauthed_tx.version();
    ptx.version = version.header();

    // ZIP-244 digests of the unsigned tx; every input sighash shares them.
    let sighash_data = PrecomputedSighashData::new_zip244(unauthed_tx, &())
        .map_err(|e| ZecError::GenericError(format!("fail to digest tx for signing: {e}")))?;
    let unauthed_tx = sighash_data.tx();

    // Calculate sighashes
    let mut sighashes = vec![];
    for (index, inp) in ptx.inputs.iter().enumerate() {
        let value = Zatoshis::from_u64(inp.value)
            .map_err(|e| ZecError::InvalidAmount(inp.value, e.into()))?;

        let script = Script(Code(hex::decode(&inp.script).map_err(|e| {
            ZecError::GenericError(format!("Invalid script hex for input {index}: {e}"))
        })?));

        // For P2PKH, the script_code is the script without the leading byte (length) and
        // the two trailing bytes (CHECKSIG). This might vary depending on script type.
        // For now, use the full script for both.
        let transparent_bundle = unauthed_tx.transparent_bundle().ok_or_else(|| {
            ZecError::GenericError(
                "transaction is missing a transparent bundle for sighash computation".into(),
            )
        })?;
        let transparent_input_data = TransparentSignableInputData::from_parts(
            transparent_bundle,
            SighashType::ALL, // Use SIGHASH_ALL constant to sign all inputs and outputs
            index,
            &script, // script_code (this is the script being executed)
            &script, // script_pubkey (for validation)
            value,
        )
        .map_err(|e| {
            ZecError::GenericError(format!("Invalid transparent input index {index}: {e:?}"))
        })?;

        // Get the sighash - this needs to match what the signer expects
        let sighash = sighash_data
            .signature_hash(&SignableInput::Transparent(transparent_input_data))
            .map_err(|e| {
                ZecError::GenericError(format!("fail to compute sighash for input {index}: {e}"))
            })?
            .as_ref()
            .to_vec();

        sighashes.push(sighash);
    }
    ptx.sighashes = sighashes;

    Ok(ptx)
}

pub fn zip317_fee(
    height: u32,
    transparent_input_count: u64,
    transparent_output_count: u64,
    op_return_output_size: u64,
    sapling_output_count: u64,
    orchard_action_count: u64,
    network: Network,
) -> Result<u64, ZecError> {
    fee_for_actions(
        zip317::FeeRule::standard(),
        (network, height),
        transparent_input_count,
        transparent_output_count,
        op_return_output_size,
        sapling_output_count,
        orchard_action_count,
    )
}

pub fn zip2009_fee(
    height: u32,
    transparent_input_count: u64,
    transparent_output_count: u64,
    op_return_output_size: u64,
    sapling_output_count: u64,
    orchard_action_count: u64,
    network: Network,
) -> Result<u64, ZecError> {
    // ZIP 2009 changes the marginal fee and leaves the ZIP 317 action sizes intact.
    let fee_rule = zip317::FeeRule::non_standard(
        Zatoshis::const_from_u64(1_000),
        zip317::GRACE_ACTIONS,
        zip317::P2PKH_STANDARD_INPUT_SIZE,
        zip317::P2PKH_STANDARD_OUTPUT_SIZE,
    )
    .ok_or_else(|| ZecError::GenericError("invalid ZIP 2009 fee parameters".into()))?;
    fee_for_actions(
        fee_rule,
        (network, height),
        transparent_input_count,
        transparent_output_count,
        op_return_output_size,
        sapling_output_count,
        orchard_action_count,
    )
}

fn fee_for_actions(
    fee_rule: zip317::FeeRule,
    target: (Network, u32),
    transparent_input_count: u64,
    transparent_output_count: u64,
    op_return_output_size: u64,
    sapling_output_count: u64,
    orchard_action_count: u64,
) -> Result<u64, ZecError> {
    let (network, height) = target;
    let t_in_sizes = std::iter::repeat_n(
        transparent::InputSize::STANDARD_P2PKH,
        transparent_input_count as usize,
    );
    let t_out_sizes = std::iter::repeat_n(
        zip317::P2PKH_STANDARD_OUTPUT_SIZE,
        transparent_output_count as usize,
    )
    .chain((op_return_output_size > 0).then_some(op_return_output_size as usize));

    let required = fee_rule.fee_required(
        &network,
        BlockHeight::from_u32(height),
        t_in_sizes,
        t_out_sizes,
        0,
        sapling_output_count as usize,
        orchard_action_count as usize,
        // Bifrost never builds Ironwood (NU6.3 pool) actions
        0,
    )?;

    Ok(required.into_u64())
}

fn populate_output_scripts(outputs: &mut [Output], network: Network) {
    for output in outputs.iter_mut() {
        if !output.script.is_empty() {
            continue;
        }
        if let Ok(script_hex) = transparent_script(output.address.clone(), network) {
            output.script = script_hex;
        }
    }
}

pub fn transparent_script(address: String, network: Network) -> Result<String, ZecError> {
    let recipient =
        Address::decode(&network, &address).ok_or(ZecError::InvalidAddress(address.clone()))?;
    match recipient {
        Address::Transparent(t) => Ok(hex::encode(t.script().to_bytes())),
        Address::Unified(u) => {
            if let Some(t) = u
                .transparent()
                .and_then(zcash_keys::address::TransparentReceiver::legacy)
            {
                Ok(hex::encode(t.script().to_bytes()))
            } else {
                Err(ZecError::GenericError(
                    "Unified address has no transparent receiver".into(),
                ))
            }
        }
        _ => Err(ZecError::NonTransparentRefundAddress(address)),
    }
}

pub fn apply_signatures(
    vault: Vec<u8>,
    ptx: PartialTx,
    signatures_der: Vec<Vec<u8>>,
    network: Network,
) -> Result<Vec<u8>, ZecError> {
    // Build the initial unauthorized transaction
    let unauthed_tx = build_unauthorized_tx(vault, &ptx, network)?;

    // Prepare secp256k1 signatures from DER format
    let secp_signatures = signatures_der
        .iter()
        .map(|s| Signature::from_der(s))
        .collect::<Result<Vec<_>, _>>()
        .map_err(|e| ZecError::GenericError(format!("invalid DER signature(s): {e}")))?;

    // ZIP-244 digests of the unsigned tx, computed once and shared by the
    // transparent and shielded signature hashes below.
    let sighash_data = PrecomputedSighashData::new_zip244(unauthed_tx, &())
        .map_err(|e| ZecError::GenericError(format!("fail to digest tx for signing: {e}")))?;
    let unauthed_tx = sighash_data.tx();

    // Apply the signatures to the transaction - transparent only, using new flow
    let signed_transparent_bundle_opt: Option<
        zcash_transparent::bundle::Bundle<zcash_transparent::bundle::Authorized, Zatoshis>,
    >;

    if let Some(unauth_transparent_bundle) = unauthed_tx.transparent_bundle().cloned() {
        // The sighash closure cannot return an error, so the first failure is
        // kept here and checked before any signature is matched.
        let sighash_err = std::cell::RefCell::new(None);
        let calculate_sighash =
            |signable_input: TransparentSignableInputData<Zatoshis>| -> [u8; 32] {
                match sighash_data.signature_hash(&SignableInput::Transparent(signable_input)) {
                    Ok(hash) => *hash.as_ref(),
                    Err(e) => {
                        sighash_err.borrow_mut().get_or_insert(e);
                        [0u8; 32]
                    }
                }
            };

        // Prepare the signing context by passing the closure.
        let mut context = unauth_transparent_bundle
            .prepare_transparent_signatures(calculate_sighash)
            .map_err(|e: zcash_transparent::builder::Error| {
                ZecError::GenericError(format!("Failed to prepare transparent signatures: {e}"))
            })?;
        if let Some(e) = sighash_err.into_inner() {
            return Err(ZecError::GenericError(format!(
                "fail to compute transparent sighash: {e}"
            )));
        }

        // Append external signatures
        context = context
            .append_external_signatures(&secp_signatures)
            .map_err(|e: zcash_transparent::builder::Error| {
                ZecError::GenericError(format!(
                    "Failed to append external transparent signatures: {e}"
                ))
            })?;

        // Finalize the signed transparent bundle
        let signed_bundle =
            context
                .finalize_signatures()
                .map_err(|e: zcash_transparent::builder::Error| {
                    ZecError::GenericError(format!(
                        "Failed to finalize transparent signatures: {e}"
                    ))
                })?;
        signed_transparent_bundle_opt = Some(signed_bundle);
    } else {
        // No transparent bundle at all
        if !secp_signatures.is_empty() {
            return Err(ZecError::GenericError(
                "Signatures provided but no transparent bundle in transaction".into(),
            ));
        }
        signed_transparent_bundle_opt = None;
    }

    // --- S H I E L D E D ---
    // 1) Compute the shared shielded signing commitment
    let shielded_sig_commitment = sighash_data
        .signature_hash(&SignableInput::Shielded)
        .map_err(|e| ZecError::GenericError(format!("fail to compute shielded sighash: {e}")))?;

    // 2) Authorize Sapling (outputs-only => no spends => empty asks)
    let mut rng = os_rng();
    let sapling_auth = unauthed_tx
        .sapling_bundle()
        .cloned()
        .map(|b| {
            // For outputs-only this just creates the (possibly empty) binding signature.
            b.apply_signatures(rng, *shielded_sig_commitment.as_ref(), &[])
        })
        .transpose()
        .map_err(|e| ZecError::GenericError(format!("Sapling authorize failed: {e}")))?;

    let orchard_auth = match unauthed_tx.orchard_bundle().cloned() {
        Some(b) => {
            // The proving key must match the bundle's circuit version
            // (the Orchard circuit changed at NU6.3/Ironwood).
            let orchard_prover =
                crate::config::orchard_prover(b.bundle_version().circuit_version())?;
            Some(
                b.create_proof(orchard_prover, &mut rng)
                    .and_then(|b| {
                        b.apply_signatures(rng, *shielded_sig_commitment.as_ref(), &[])
                    })
                    .map_err(|e| {
                        ZecError::GenericError(format!("Orchard authorize failed: {e}"))
                    })?,
            )
        }
        None => None,
    };


    // Reconstruct the transaction with the signed transparent bundle
    // and other bundles from the original unauthed_tx
    let tx_data = TransactionData::from_parts(
        unauthed_tx.version(),
        unauthed_tx.consensus_branch_id(),
        unauthed_tx.lock_time(),
        unauthed_tx.expiry_height(),
        signed_transparent_bundle_opt,
        None, // unauthed_tx.sprout_bundle().cloned(),
        sapling_auth,
        orchard_auth,
    )
    .map_err(|e| ZecError::GenericError(format!("fail to assemble signed tx: {e}")))?;

    // Serialize the signed transaction
    let tx = tx_data
        .freeze()
        .map_err(|e| ZecError::GenericError(format!("fail to freeze tx_data: {e}")))?;
    let mut buffer = vec![];
    tx.write(&mut buffer)
        .map_err(|e| ZecError::GenericError(format!("fail to write tx_data to buffer: {e}")))?;

    Ok(buffer)
}

fn decode_hexstring(s: &str) -> Result<Vec<u8>, ZecError> {
    hex::decode(s).map_err(|_| ZecError::GenericError("Invalid Hex string".into()))
}

fn to_ba<const N: usize>(v: &[u8]) -> Result<[u8; N], ZecError> {
    let v: Result<[u8; N], _> = v.try_into();
    v.map_err(|e| {
        ZecError::GenericError(format!(
            "fail to convert slice to array of size {N}, err: {e}"
        ))
    })
}

fn to_hash(s: &str) -> Result<[u8; 32], ZecError> {
    let mut v = decode_hexstring(s)?;
    v.reverse();
    to_ba(&v)
}

pub fn get_ovk(pubkey: Vec<u8>) -> Result<Vec<u8>, ZecError> {
    let hash = blake2b_simd::Params::new()
        .hash_length(32)
        .personal(b"Zcash_Maya_OVK__")
        .hash(&pubkey);
    let ovk = hash.as_bytes().to_vec();
    Ok(ovk)
}

#[derive(serde::Serialize)]
struct PtxSeedView<'a> {
    height: u32,
    expiry_height: u32,
    fee: u64,
    inputs: &'a [UTXO],
    outputs: &'a [Output],
    network: u8, // 0=Main, 1=Test, 2=Regtest
}

fn rng_from_ptx(ptx: &PartialTx, network: Network) -> Result<ChaCha20Rng, ZecError> {
    let network_id = match network {
        Network::Main => 0,
        Network::Test => 1,
        Network::Regtest => 2,
    };

    let seed_view = PtxSeedView {
        height: ptx.height,
        expiry_height: ptx.expiry_height,
        fee: ptx.fee,
        inputs: &ptx.inputs,
        outputs: &ptx.outputs,
        network: network_id,
    };

    let h = blake2b_simd::Params::new()
        .hash_length(32)
        .personal(b"ZEC_TX_SEED")
        .hash(
            &bincode::serialize(&seed_view)
                .map_err(|e| ZecError::GenericError(format!("seed serialize: {e}")))?,
        );

    Ok(ChaCha20Rng::from_seed(to_ba(h.as_bytes())?))
}

/// Consensus branch the tx signs under: the caller-supplied `branch_id` when
/// set, otherwise the compiled activation schedule at `height`. An id this
/// library does not know is rejected rather than replaced.
fn branch_for_ptx(
    ptx: &PartialTx,
    network: &Network,
    height: BlockHeight,
) -> Result<BranchId, ZecError> {
    if ptx.branch_id == 0 {
        return Ok(BranchId::for_height(network, height));
    }
    BranchId::try_from(ptx.branch_id).map_err(|e| {
        ZecError::GenericError(format!(
            "unsupported consensus branch id {:#010x}: {e}",
            ptx.branch_id
        ))
    })
}

fn build_unauthorized_tx(
    vault: Vec<u8>,
    ptx: &PartialTx,
    network: Network,
) -> Result<TransactionData<zcash_primitives::transaction::Unauthorized>, ZecError> {
    // Use canonical subset seeding to avoid changes when PartialTx is mutated
    let mut tx_rng = rng_from_ptx(ptx, network)?;
    // Use all-zeros OVK for customer outputs to enable public memo recovery
    let zero_ovk = [0u8; 32];

    let pk = PublicKey::from_slice(&vault).map_err(|e| ZecError::InvalidVaultPubkey(e.into()))?;

    // Transparent inputs
    let mut tbuilder = TransparentBuilder::empty();
    for i in &ptx.inputs {
        let op = OutPoint::new(to_hash(&i.txid)?, i.vout);
        let value = Zatoshis::from_u64(i.value)
            .map_err(|e| ZecError::InvalidAmount(i.value, e.into()))?;
        let script_pubkey = Script(Code(
            hex::decode(&i.script)
                .map_err(|e| ZecError::GenericError(format!("Invalid script hex: {e}")))?,
        ));
        let coin = TxOut::new(value, script_pubkey);
        tbuilder
            .add_p2pkh_input(pk, op, coin)
            .map_err(|e| ZecError::GenericError(format!("Failed to add transparent input: {e}")))?;
    }

    // Consensus branch for the target height, needed both for the Orchard
    // bundle version (which changes at NU6.3/Ironwood) and the tx version below.
    // ptx.height must be the height the tx will be MINED at (chain tip + 1, set
    // by the Go signer), not the tip itself: at an upgrade boundary the tip and
    // the next block belong to different branches, and ZIP-244 commits the
    // branch id into the txid and every sighash.
    let height = BlockHeight::from_u32(ptx.height);
    let branch = branch_for_ptx(ptx, &network, height)?;

    // Shielded outputs-only builders (no shielded spends)
    let mut sbuilder = sapling::builder::Builder::new(
        Zip212Enforcement::On,
        sapling::builder::BundleType::Transactional {
            bundle_required: false,
        },
        sapling::Anchor::empty_tree(), // fine if no Sapling spends
    );
    let obundle_version = bundle_version_for_branch(branch, orchard::ValuePool::Orchard)
        .ok_or_else(|| {
            ZecError::GenericError(format!(
                "no Orchard bundle version for consensus branch {branch:?}"
            ))
        })?;
    // Outputs-only Orchard bundle: pass the bundle-version's default flag set
    // rather than a hand-constructed one. Least Authority Issue S3 asked for
    // Flags::SPENDS_DISABLED here to statically enforce the outputs-only
    // invariant, and that was the pre-NU6.3 fix; NU6.3 constrained the encoding
    // of Orchard-pool bundle versions so that Flags::SPENDS_DISABLED (which
    // carries cross_address_enabled=true) is not representable under the
    // Orchard/V3 bundle version returned for post-NU6.3 heights (see
    // orchard::bundle::Flags::to_byte). No public Orchard API constructs
    // {spends: false, cross_address_enabled: false}; using the version-default
    // flag set keeps encoding valid while the routing at line ~579 still gates
    // Orchard outputs on cross_address_enabled. Tracked as follow-up (see MR
    // discussion) to add a runtime assert that no Orchard spends are ever
    // added through this builder path.
    let mut obuilder = orchard::builder::Builder::new(
        orchard::builder::BundleType::Transactional {
            bundle_required: false,
            pad_to_minimum: None,
        },
        obundle_version,
        obundle_version.default_flags(),
        orchard::Anchor::empty_tree(), // fine if no Orchard spends
    )
    .map_err(|e| ZecError::GenericError(format!("Cannot create orchard builder: {e}")))?;

    // Least Authority Issue S3 (post-review — Bitol): NU6.3 constrained
    // Orchard-pool bundle-version encoding such that
    // `Flags::SPENDS_DISABLED` (which carries cross_address_enabled=true) is
    // not representable under Orchard/V3, so the original audit fix of
    // passing SPENDS_DISABLED to the builder isn't reachable. Enforce the
    // outputs-only invariant at compile time instead: handle_receiver only
    // gets an `OrchardOutputsSink`, which is a narrow wrapper that exposes
    // exactly `add_output`. `.add_spend` is not a member of the wrapper, so
    // any future change that tries to add an Orchard spend through
    // handle_receiver fails to compile — no runtime assertion, no
    // release-vs-debug divergence.
    let mut osink = OrchardOutputsSink { inner: &mut obuilder };

    // Route each output via handle_receiver (shielded memos inline; transparent memo appended last)
    let mut transparent_memo: Option<String> = None;
    for o in &ptx.outputs {
        let recipient = Address::decode(&network, &o.address)
            .ok_or(ZecError::InvalidAddress(o.address.clone()))?;

        let mut hr = |rx: Receiver, memo: &str| {
            handle_receiver(
                rx,
                o.amount,
                memo,
                &zero_ovk,
                &mut tbuilder,
                &mut sbuilder,
                &mut osink,
            )
        };

        match recipient {
            // it's safe to enable TEX here as caller validates recipient addresses with versioned validation
            Address::Tex(_) | Address::Transparent(_) => {
                let t = recipient.to_transparent_address().ok_or_else(|| {
                    ZecError::GenericError("TEX/transparent address missing payload".into())
                })?;
                if !o.memo.is_empty() {
                    if transparent_memo.is_some() {
                        return Err(ZecError::GenericError(
                            "multiple transparent memos are not supported".into(),
                        ));
                    }
                    transparent_memo = Some(o.memo.clone());
                }
                hr(Receiver::Transparent(t), "")?;
            }
            Address::Sapling(s) => hr(Receiver::Sapling(*s), &o.memo)?,
            Address::Unified(u) => {
                // Sapling-first on BOTH sides of the NU6.3 activation, matching
                // normalize_address_for_outbound_v130 (addr.rs): the state machine
                // normalizes the expected outbound address without knowing the
                // Zcash height the tx will be mined at, so the receiver order
                // must not change across the boundary — an outbound built just
                // before activation but observed just after would otherwise fail
                // to match. ZIP 2006 additionally makes the Orchard pool
                // spend-only from NU6.3, so Orchard is only a last resort for
                // orchard-only UAs while such outputs are still allowed.
                let orchard_outputs_allowed =
                    obundle_version.default_flags().cross_address_enabled();
                if let Some(&sap) = u.sapling() {
                    hr(Receiver::Sapling(sap), &o.memo)?;
                } else if let Some(&taddr) = u
                    .transparent()
                    .and_then(zcash_keys::address::TransparentReceiver::legacy)
                {
                    if !o.memo.is_empty() {
                        if transparent_memo.is_some() {
                            return Err(ZecError::GenericError(
                                "multiple transparent memos are not supported".into(),
                            ));
                        }
                        transparent_memo = Some(o.memo.clone());
                    }
                    hr(Receiver::Transparent(taddr), "")?;
                } else if let Some(&orch) = u.orchard().filter(|_| orchard_outputs_allowed) {
                    hr(Receiver::Orchard(orch), &o.memo)?;
                } else {
                    return Err(ZecError::GenericError(
                        "Unified address has no usable receiver".into(),
                    ));
                }
            }
        }
    }

    if let Some(memo) = transparent_memo {
        if memo.len() > 80 {
            return Err(ZecError::GenericError("OP_RETURN memo > 80 bytes".into()));
        }
        add_null_data_output(&mut tbuilder, memo.as_bytes())?;
    }

    // Build bundles
    let tbundle = tbuilder.build();

    // --- S A P L I N G ---
    let sbundle: Option<
        sapling::Bundle<
            sapling::builder::InProgress<sapling::builder::Proven, sapling::builder::Unsigned>,
            zcash_protocol::value::ZatBalance,
        >,
    > = sbuilder
        // outputs-only: pass &[] for spends
        .build::<LocalTxProver, LocalTxProver, _, zcash_protocol::value::ZatBalance>(
            &[],
            &mut tx_rng,
        )
        .map_err(|e| ZecError::GenericError(format!("Cannot build sapling bundle: {e}")))?
        .map(|(ubundle, _meta)| {
            let sapling_prover = crate::config::sapling_prover()?;
            Ok::<_, ZecError>(ubundle.create_proofs(
                sapling_prover,
                sapling_prover,
                &mut tx_rng,
                (),
            ))
        })
        .transpose()?;


    // --- O R C H A R D ---
    // The OrchardOutputsSink borrow of obuilder is released here, so the
    // build() call below reclaims exclusive access to add sighash inputs
    // and produce the unauthorized bundle.
    drop(osink);

    let obundle: Option<
        orchard::Bundle<
            orchard::builder::InProgress<
                orchard::builder::Unproven,
                orchard::builder::Unauthorized,
            >,
            zcash_protocol::value::ZatBalance,
        >,
    > = obuilder
        .build::<zcash_protocol::value::ZatBalance>(&mut tx_rng)
        .map_err(|e| ZecError::GenericError(format!("Cannot build orchard bundle: {e}")))?
        .map(|(ubundle_unproven, _meta)| ubundle_unproven); // Just use the unproven bundle


    // (Optional) static type check — only when shielded is enabled
    let _: Option<
        orchard::Bundle<
            <Unauthorized as Authorization>::OrchardAuth,
            zcash_protocol::value::ZatBalance,
        >,
    > = obundle;

    // Version / branch / expiry
    // `branch` was derived above from the actual target height for the network.
    // Keep emitting v5 transactions from NU6.3 onwards: v5 remains consensus-valid
    // (ZIP 229 only adds v6), the whole ecosystem mines/relays/indexes it, and it
    // avoids the new v6 serialization (empty Ironwood bundle) — only the
    // sighash/txid branch id changes at activation. In regtest, zebra's `generate`
    // miner was observed to leave v6 transactions unmined in the mempool.
    // Revisit when Ironwood-pool support lands.
    let version = match TxVersion::suggested_for_branch(branch) {
        TxVersion::V6 => TxVersion::V5,
        v => v,
    };
    let expiry = if ptx.expiry_height == 0 {
        BlockHeight::from_u32(0)
    } else {
        BlockHeight::from_u32(ptx.expiry_height)
    };

    TransactionData::from_parts(
        version, branch, 0,      // lock_time
        expiry, // 0 = never expires
        tbundle, None,    // Sprout
        sbundle, // Option<Sapling bundle (authorized)>
        obundle, // Option<Orchard bundle (proved, Unauthorized auth state)
    )
    .map_err(|e| ZecError::GenericError(format!("fail to assemble tx: {e}")))
}

/// OrchardOutputsSink is a compile-time enforcement of the outputs-only
/// invariant on the Orchard builder used by build_unauthorized_tx. It wraps
/// an `orchard::builder::Builder` and re-exports exactly `add_output`;
/// `.add_spend` is not a member, so any future change that tries to add an
/// Orchard spend through handle_receiver simply fails to compile. This is
/// the compile-time follow-up asked for by Least Authority Issue S3 review
/// (Bitol on !811): a `debug_assert!` on a never-incremented counter is
/// tautological AND is stripped from release builds where debug_assertions
/// is off; type-narrowing survives both critiques.
pub(crate) struct OrchardOutputsSink<'a> {
    inner: &'a mut orchard::builder::Builder,
}

impl<'a> OrchardOutputsSink<'a> {
    fn add_output(
        &mut self,
        ovk: Option<OutgoingViewingKey>,
        recipient: orchard::Address,
        value: NoteValue,
        memo: [u8; 512],
    ) -> Result<(), orchard::builder::OutputError> {
        self.inner.add_output(ovk, recipient, value, memo)
    }
}

fn handle_receiver(
    receiver: Receiver,
    amount: u64,
    memo: &str,
    ovk: &[u8],
    tbuilder: &mut TransparentBuilder<Zatoshis>,
    sbuilder: &mut sapling::builder::Builder,
    obuilder: &mut OrchardOutputsSink,
) -> Result<(), ZecError> {
    match receiver {
        Receiver::Transparent(transparent_address) => {
            let amount = Zatoshis::from_u64(amount)
                .map_err(|e| ZecError::InvalidAmount(amount, e.into()))?;
            tbuilder
                .add_output(&transparent_address, amount)
                .map_err(to_zecerror(anyhow!("Cannot add transparent output")))?;
            if !memo.is_empty() {
                if memo.len() > 80 {
                    return Err(ZecError::GenericError("OP_RETURN memo > 80 bytes".into()));
                }
                add_null_data_output(tbuilder, memo.as_bytes())?;
            }
        }
        Receiver::Sapling(payment_address) => {
            let ovk_bytes = to_ba(ovk)?;
            let memo_bytes = memo_bytes_for_shielded_output(memo)?;
            sbuilder
                .add_output(
                    Some(sapling::keys::OutgoingViewingKey(ovk_bytes)),
                    payment_address,
                    sapling::value::NoteValue::from_raw(amount),
                    memo_bytes.into_bytes(),
                )
                .map_err(|e| ZecError::GenericError(e.to_string()))?;
        }
        Receiver::Orchard(address) => {
            let ovk_bytes = to_ba(ovk)?;
            let memo_bytes = memo_bytes_for_shielded_output(memo)?;
            obuilder
                .add_output(
                    Some(OutgoingViewingKey::from(ovk_bytes)),
                    address,
                    NoteValue::from_raw(amount),
                    memo_bytes.into_bytes(),
                )
                .map_err(|e| ZecError::GenericError(e.to_string()))?;
        }
        Receiver::PqP2sh(_) => {
            return Err(ZecError::GenericError(
                "post-quantum P2SH receivers are not supported".into(),
            ));
        }
    }

    Ok::<_, ZecError>(())
}

fn memo_bytes_for_shielded_output(memo: &str) -> Result<MemoBytes, ZecError> {
    if memo.is_empty() {
        return Ok(MemoBytes::from(Memo::Empty));
    }

    let memo_bytes = memo.as_bytes();
    if memo_bytes.len() > 512 {
        return Err(ZecError::InvalidMemo(
            memo.to_string(),
            anyhow!("shielded memo exceeds 512 bytes"),
        ));
    }

    let mut padded = [0u8; 512];
    padded[..memo_bytes.len()].copy_from_slice(memo_bytes);

    MemoBytes::from_bytes(&padded).map_err(|e| {
        ZecError::InvalidMemo(
            memo.to_string(),
            anyhow!("failed to encode memo bytes: {e}"),
        )
    })
}

pub fn compute_txid(vault: Vec<u8>, ptx: PartialTx, network: Network) -> Result<String, ZecError> {
    // build the initial unauthorized transaction
    let unauthed_tx = build_unauthorized_tx(vault, &ptx, network)?;
    // Canonical Zcash TXID via ZIP-244 (see build_ptx above for the rationale
    // for using to_txid instead of signature_hash). TxId::Display emits the
    // digest in RPC/display byte order (reversed relative to the internal
    // digest), which is what every Go consumer and every Zcash node expects.
    let txid = zip244_txid(&unauthed_tx)?;
    Ok(txid.to_string())
}

/// ZIP-244 txid of a v5/v6 transaction from its effecting-data digests.
fn zip244_txid<A: Authorization>(
    tx: &TransactionData<A>,
) -> Result<zcash_protocol::TxId, ZecError> {
    let txid_parts = tx
        .txid_digests(&())
        .map_err(|e| ZecError::GenericError(format!("fail to digest tx: {e}")))?;
    to_txid(tx.version(), tx.consensus_branch_id(), &txid_parts).ok_or_else(|| {
        ZecError::GenericError(format!("no ZIP-244 txid for tx version {:?}", tx.version()))
    })
}

/// Adds a zero-value OP_RETURN output carrying `data`. The script is
/// `OP_RETURN <push data>`, byte-identical to the removed
/// `TransparentBuilder::add_null_data_output` of zcash_transparent 0.11.
fn add_null_data_output(
    tbuilder: &mut TransparentBuilder<Zatoshis>,
    data: &[u8],
) -> Result<(), ZecError> {
    const MAX_OP_RETURN_RELAY_BYTES: usize = 80;
    if data.len() > MAX_OP_RETURN_RELAY_BYTES {
        return Err(ZecError::GenericError("OP_RETURN memo > 80 bytes".into()));
    }
    let push = zcash_script::op::push_value(data)
        .ok_or_else(|| ZecError::GenericError("Cannot add transparent memo".into()))?;
    let script = zcash_script::script::Component(vec![zcash_script::op::RETURN, push]);
    tbuilder.add_script_output(&script, Zatoshis::ZERO);
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::config::init_zec;
    use crate::keys::derive_account_from_mnemonic;

    #[test]
    fn test_seed_determinism_between_build_calls() -> Result<(), ZecError> {
        // Create a simple PartialTx with minimal data (no need for realistic scripts)
        let mock_utxo = UTXO {
            txid: "1111111111111111111111111111111111111111111111111111111111111111".to_string(),
            vout: 0,
            script: "76a914389ffce9cd9ae88dcc0631e88a821ffdbe9bfe261588ac".to_string(),
            value: 1_000_000_000,
            height: 100,
        };

        let original_ptx = PartialTx {
            height: 100,
            txid: vec![],
            inputs: vec![mock_utxo],
            outputs: vec![Output {
                address: "tmTest123456789012345678901234567890".to_string(), // Simple transparent address
                amount: 999_900_000,
                memo: "".to_string(),
                script: String::new(),
            }],
            fee: 100_000,
            sighashes: vec![],
            expiry_height: 0,
            version: 0,
            branch_id: 0,
        };

        // Test the seed generation directly by capturing the actual seeds
        let seed1 = {
            let seed_view = PtxSeedView {
                height: original_ptx.height,
                expiry_height: original_ptx.expiry_height,
                fee: original_ptx.fee,
                inputs: &original_ptx.inputs,
                outputs: &original_ptx.outputs,
                network: 1, // Test network
            };
            let h = blake2b_simd::Params::new()
                .hash_length(32)
                .personal(b"ZEC_TX_SEED")
                .hash(&bincode::serialize(&seed_view).unwrap());
            hex::encode(h.as_bytes())
        };

        // Second call with mutated ptx (simulate what happens after build_ptx)
        let mut mutated_ptx = original_ptx.clone();
        mutated_ptx.txid = vec![0xaa; 32]; // Fill with dummy txid
        mutated_ptx.sighashes = vec![vec![0xbb; 32]]; // Fill with dummy sighashes
        mutated_ptx.version = 4; // Set version

        let seed2 = {
            let seed_view = PtxSeedView {
                height: mutated_ptx.height,
                expiry_height: mutated_ptx.expiry_height,
                fee: mutated_ptx.fee,
                inputs: &mutated_ptx.inputs,
                outputs: &mutated_ptx.outputs,
                network: 1, // Test network
            };
            let h = blake2b_simd::Params::new()
                .hash_length(32)
                .personal(b"ZEC_TX_SEED")
                .hash(&bincode::serialize(&seed_view).unwrap());
            hex::encode(h.as_bytes())
        };

        // Verify they are identical!
        assert_eq!(
            seed1, seed2,
            "Seeds should be identical due to canonical seeding!"
        );

        Ok(())
    }

    #[test]
    fn test_complete_deterministic_flow_validation() -> Result<(), ZecError> {
        // This test validates that the ENTIRE flow produces identical results
        let network = Network::Test;
        init_zec().unwrap();

        let mnemonic = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about";
        let account = derive_account_from_mnemonic(mnemonic.to_string(), network).unwrap();

        // Derive the UTXO's script_pubkey from the account's own transparent address so it is a
        // well-formed P2PKH script whose hash matches `account.public_key`. The previous
        // hard-coded value had a 21-byte hash (an invalid P2PKH script) and was only accepted
        // because the pre-NU6.2 transparent builder did not validate input scripts; the new
        // `add_p2pkh_input` parses and validates them.
        let utxo_script = transparent_script(account.transparent.clone(), network)?;

        // Create a realistic T->Sapling transaction
        let mock_utxo = UTXO {
            txid: "1111111111111111111111111111111111111111111111111111111111111111".to_string(),
            vout: 0,
            script: utxo_script,
            value: 1_000_000_000,
            height: 100,
        };

        // Height must map to a modern branch: the builder derives the orchard
        // bundle version from `BranchId::for_height`, and pre-NU5 branches have
        // no orchard bundle at all. 4,200,000 is post-NU6.3 on testnet.
        let original_ptx = PartialTx {
            height: 4_200_000,
            txid: vec![],
            inputs: vec![mock_utxo],
            outputs: vec![Output {
                address: account.sapling.clone(),
                amount: 999_900_000,
                memo: "test".to_string(),
                script: String::new(),
            }],
            fee: 100_000,
            sighashes: vec![],
            expiry_height: 0,
            version: 0,
            branch_id: 0,
        };

        // Build transaction twice and verify transaction IDs are identical
        let tx1 = build_unauthorized_tx(account.public_key.clone(), &original_ptx, network)?;
        let txid1 = tx1.txid_digests(&()).expect("digest tx1");

        let tx2 = build_unauthorized_tx(account.public_key.clone(), &original_ptx, network)?;
        let txid2 = tx2.txid_digests(&()).expect("digest tx2");

        // Verify the sapling digests are identical (most relevant for our fix)
        assert_eq!(
            txid1.sapling_digest(), txid2.sapling_digest(),
            "Sapling digests should be identical!"
        );

        // Also verify sapling bundle bytes if present
        if let (Some(bundle1), Some(bundle2)) = (tx1.sapling_bundle(), tx2.sapling_bundle()) {
            // Compare some deterministic properties
            assert_eq!(
                bundle1.shielded_outputs().len(),
                bundle2.shielded_outputs().len(),
                "Sapling output counts should match"
            );
        }

        Ok(())
    }

    #[test]
    fn test_ironwood_activation_boundary_mainnet() -> Result<(), ZecError> {
        // NU6.3 (Ironwood) activates on mainnet at block 3,428,143. A tx built
        // for the tip's branch at tip 3,428,142 (NU6.2) cannot be mined in the
        // next block (NU6.3): ZIP-244 commits the branch id into the txid and
        // every sighash. This is why the Go signer passes tip + 1 as ptx.height.
        const MAINNET_NU6_3_HEIGHT: u32 = 3_428_143;

        let network = Network::Main;
        init_zec().unwrap();

        let mnemonic = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about";
        let account = derive_account_from_mnemonic(mnemonic.to_string(), network).unwrap();
        let utxo_script = transparent_script(account.transparent.clone(), network)?;

        let ptx_at = |height: u32| PartialTx {
            height,
            txid: vec![],
            inputs: vec![UTXO {
                txid: "1111111111111111111111111111111111111111111111111111111111111111"
                    .to_string(),
                vout: 0,
                script: utxo_script.clone(),
                value: 1_000_000_000,
                height: 100,
            }],
            outputs: vec![Output {
                address: account.transparent.clone(),
                amount: 999_900_000,
                memo: String::new(),
                script: String::new(),
            }],
            fee: 100_000,
            sighashes: vec![],
            expiry_height: 0,
            version: 0,
            branch_id: 0,
        };

        let last_nu62 = build_ptx(
            account.public_key.clone(),
            ptx_at(MAINNET_NU6_3_HEIGHT - 1),
            network,
        )?;
        let first_nu63 = build_ptx(
            account.public_key.clone(),
            ptx_at(MAINNET_NU6_3_HEIGHT),
            network,
        )?;

        // Both sides stay on the pinned v5 format...
        assert_eq!(last_nu62.version, first_nu63.version, "both must be v5");
        // ...but the branch id change must alter the txid and every sighash.
        assert_ne!(
            last_nu62.txid, first_nu63.txid,
            "txid must commit to the consensus branch id across the Ironwood boundary"
        );
        assert_ne!(
            last_nu62.sighashes, first_nu63.sighashes,
            "sighashes must commit to the consensus branch id across the Ironwood boundary"
        );

        Ok(())
    }

    #[test]
    fn caller_branch_id_overrides_compiled_schedule() -> Result<(), ZecError> {
        // bifrost signs under the branch its zebra node reports for the target
        // height, not the library's compiled schedule. The same ptx signed under
        // two branch ids must differ in txid and every sighash; an id the
        // library does not know must fail instead of falling back.
        const MAINNET_NU6_3_HEIGHT: u32 = 3_428_143;
        const NU6_2_BRANCH: u32 = 0x5437_f330;
        const NU6_3_BRANCH: u32 = 0x37a5_165b;

        let network = Network::Main;
        init_zec().unwrap();
        let mnemonic = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about";
        let account = derive_account_from_mnemonic(mnemonic.to_string(), network).unwrap();
        let utxo_script = transparent_script(account.transparent.clone(), network)?;

        let ptx_with = |branch_id: u32| PartialTx {
            height: MAINNET_NU6_3_HEIGHT,
            txid: vec![],
            inputs: vec![UTXO {
                txid: "1111111111111111111111111111111111111111111111111111111111111111"
                    .to_string(),
                vout: 0,
                script: utxo_script.clone(),
                value: 1_000_000_000,
                height: 100,
            }],
            outputs: vec![Output {
                address: account.transparent.clone(),
                amount: 999_900_000,
                memo: String::new(),
                script: String::new(),
            }],
            fee: 100_000,
            sighashes: vec![],
            expiry_height: 0,
            version: 0,
            branch_id,
        };

        let compiled = build_ptx(account.public_key.clone(), ptx_with(0), network)?;
        let explicit_same =
            build_ptx(account.public_key.clone(), ptx_with(NU6_3_BRANCH), network)?;
        assert_eq!(compiled.txid, explicit_same.txid);
        assert_eq!(compiled.sighashes, explicit_same.sighashes);

        let explicit_other =
            build_ptx(account.public_key.clone(), ptx_with(NU6_2_BRANCH), network)?;
        assert_eq!(explicit_other.version, explicit_same.version, "both must be v5");
        assert_ne!(explicit_other.txid, explicit_same.txid);
        assert_ne!(explicit_other.sighashes, explicit_same.sighashes);

        assert!(build_ptx(account.public_key.clone(), ptx_with(0xdead_beef), network).is_err());
        Ok(())
    }

    #[test]
    fn signs_under_nu8_branch_id() -> Result<(), ZecError> {
        // NU8 (ZIP 280) activates on testnet at 4,726,000 with branch id
        // 0x42e13092. A vault outbound for a post-NU8 height must build, sign
        // and serialize under that branch, and its digests must differ from
        // the same tx under NU7.
        const TESTNET_NU8_HEIGHT: u32 = 4_726_000;
        const NU7_BRANCH: u32 = 0x7719_0ad9;
        const NU8_BRANCH: u32 = 0x42e1_3092;
        assert_eq!(u32::from(BranchId::Nu8), NU8_BRANCH);

        let network = Network::Test;
        init_zec().unwrap();
        let mnemonic = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about";
        let account = derive_account_from_mnemonic(mnemonic.to_string(), network).unwrap();
        let utxo_script = transparent_script(account.transparent.clone(), network)?;

        let ptx_with = |branch_id: u32| PartialTx {
            height: TESTNET_NU8_HEIGHT,
            txid: vec![],
            inputs: vec![UTXO {
                txid: "1111111111111111111111111111111111111111111111111111111111111111"
                    .to_string(),
                vout: 0,
                script: utxo_script.clone(),
                value: 1_000_000_000,
                height: 100,
            }],
            outputs: vec![Output {
                address: account.transparent.clone(),
                amount: 999_900_000,
                memo: "=:c".to_string(),
                script: String::new(),
            }],
            fee: 100_000,
            sighashes: vec![],
            expiry_height: TESTNET_NU8_HEIGHT + 40,
            version: 0,
            branch_id,
        };

        let nu8 = build_ptx(account.public_key.clone(), ptx_with(NU8_BRANCH), network)?;
        let nu7 = build_ptx(account.public_key.clone(), ptx_with(NU7_BRANCH), network)?;
        assert_eq!(nu8.version, nu7.version, "NU8 keeps the v5 format");
        assert_ne!(nu8.txid, nu7.txid, "txid must commit to the NU8 branch id");
        assert_ne!(nu8.sighashes, nu7.sighashes, "sighash must commit to the NU8 branch id");

        // Sign each sighash with the vault key, as TSS would, and finalize.
        let sk = SecretKey::from_secret_bytes(
            account.private_key.as_slice().try_into().expect("32-byte key"),
        )
        .expect("valid key");
        let sigs = nu8
            .sighashes
            .iter()
            .map(|h| {
                let msg = secp256k1::Message::from_digest(
                    h.as_slice().try_into().expect("32-byte sighash"),
                );
                secp256k1::ecdsa::sign(msg, &sk).serialize_der().to_vec()
            })
            .collect::<Vec<_>>();
        let raw = apply_signatures(account.public_key.clone(), nu8.clone(), sigs, network)?;

        // v5 header: version, version group id, then the consensus branch id.
        assert_eq!(&raw[8..12], &NU8_BRANCH.to_le_bytes());
        assert_eq!(crate::raw_txid::txid_from_raw(raw)?, hex::encode(&nu8.txid));
        Ok(())
    }
}
