#![allow(unused_imports)]
#![allow(unpredictable_function_pointer_comparisons)]

use once_cell::sync::OnceCell;

use tracing::{debug, error, info, warn}; // Import tracing macros
use tracing_subscriber::layer::SubscriberExt as _;
use tracing_subscriber::util::SubscriberInitExt as _;
use tracing_subscriber::{fmt, EnvFilter};

// Declare modules
pub mod addr;
mod addr_v135;
pub mod config;
pub mod error;
pub mod keys;
pub mod memo_decrypt;
pub mod network;
#[cfg(feature = "shielded")]
pub mod orchard_sender;
#[cfg(feature = "shielded")]
pub mod sapling_sender;
#[cfg(feature = "shielded")]
mod sender_expiry;
mod rng;
mod raw_txid;
pub use crate::raw_txid::txid_from_raw;
pub mod tx;

pub use crate::keys::{
    branch_id_for_height, branch_id_value_for_height, build_unified_address_from_components,
    derive_account_from_mnemonic, derive_inbound_shielded_info, derive_ivks_from_uivk,
    derive_uivk_from_ufvk, derive_unified_address_components, shielded_features_enabled,
    uivk_matches_unified_address, BranchId, InboundShieldedInfo, ShieldedIvks,
    UnifiedAddressComponents, ZecAccount,
};

#[cfg(feature = "e2e")]
#[allow(clippy::uninlined_format_args, clippy::single_match)]
pub mod regtest_integration;

// Import the functions needed by the UniFFI scaffolding
use crate::addr::{
    is_or_has_transparent_v125 as is_or_has_transparent_v125_impl,
    is_or_has_transparent_v127 as is_or_has_transparent_v127_impl,
    is_or_has_transparent_v136 as is_or_has_transparent_v136_impl,
    is_transparent_address_v124 as is_transparent_address_v124_impl,
    normalize_address_for_outbound_v127 as normalize_address_for_outbound_v127_impl,
    normalize_address_for_outbound_v130 as normalize_address_for_outbound_v130_impl,
    normalize_address_for_outbound_v136 as normalize_address_for_outbound_v136_impl,
    transparent_receiver_for_outbound_v1355 as transparent_receiver_for_outbound_v1355_impl,
    transparent_receiver_for_outbound_v136 as transparent_receiver_for_outbound_v136_impl,
    validate_address_v1,
    validate_address_v124,
    validate_address_v127, // feat/tex-zec-new
    validate_address_v130, // feat/zec-nu63-ironwood
    validate_address_v136, // feat/zec-nu7: also accept ZIP 316 Revision 2 UAs
};
use crate::config::{init_logger, init_zec};
use crate::error::ZecError;
pub use crate::memo_decrypt::{
    decrypt_shielded_outputs, try_decrypt_orchard_memo, try_decrypt_sapling_memo,
    DecryptedShieldedOutput, ShieldedPool,
};
use crate::network::Network;
#[cfg(feature = "shielded")]
use crate::orchard_sender::{
    build_orchard_witness_from_blocks, decrypt_orchard_notes_in_tx,
    send_from_orchard_to_transparent, send_from_orchard_to_transparent_with_expiry,
    send_orchard_shielded_memo, send_orchard_shielded_memo_with_expiry, OrchardDecryptedNote,
    OrchardSpendableNote, OrchardWitnessParts,
};
#[cfg(feature = "shielded")]
use crate::sapling_sender::{
    build_witness_from_blocks, decrypt_notes_in_tx, send_from_sapling_to_transparent,
    send_from_sapling_to_transparent_with_expiry, send_sapling_shielded_memo,
    send_sapling_shielded_memo_with_expiry, DecryptedNote, SpendableNote, WitnessParts,
};
use crate::tx::transparent_script as transparent_script_impl;
use crate::tx::{
    apply_signatures, build_ptx, compute_txid, get_ovk, zip2009_fee, zip317_fee, Output, PartialTx,
    Sighash, Sighashes, UTXO,
};

// Stub functions for when shielded feature is not enabled
#[cfg(not(feature = "shielded"))]
pub fn send_from_sapling_to_transparent(
    _mnemonic: String,
    _network: Network,
    _notes_to_spend: Vec<SpendableNote>,
    _to_transparent_address: String,
    _anchor_bytes: Vec<u8>,
    _target_height: u32,
    _memo: Option<String>,
) -> Result<Vec<u8>, ZecError> {
    Err(ZecError::GenericError(
        "Sapling transactions not supported in production mode".into(),
    ))
}

#[cfg(not(feature = "shielded"))]
#[allow(clippy::too_many_arguments)]
pub fn send_from_sapling_to_transparent_with_expiry(
    _mnemonic: String,
    _network: Network,
    _notes_to_spend: Vec<SpendableNote>,
    _to_transparent_address: String,
    _anchor_bytes: Vec<u8>,
    _target_height: u32,
    _memo: Option<String>,
    _expiry_height: Option<u32>,
) -> Result<Vec<u8>, ZecError> {
    Err(ZecError::GenericError(
        "Sapling transactions not supported in production mode".into(),
    ))
}

#[cfg(not(feature = "shielded"))]
#[allow(clippy::too_many_arguments)]
pub fn build_witness_from_blocks(
    _mnemonic: String,
    _network: Network,
    _diversifier: Vec<u8>,
    _value: u64,
    _rseed: Vec<u8>,
    _zip212: bool,
    _blocks_txs: Vec<Vec<Vec<u8>>>,
    _branch_id_at_anchor: BranchId,
    _expected_root: Option<Vec<u8>>,
) -> Result<WitnessParts, ZecError> {
    Err(ZecError::GenericError(
        "Sapling witness building not supported in production mode".into(),
    ))
}

#[cfg(not(feature = "shielded"))]
#[allow(clippy::too_many_arguments)]
pub fn send_sapling_shielded_memo(
    _mnemonic: String,
    _network: Network,
    _notes_to_spend: Vec<SpendableNote>,
    _to_transparent_address: String,
    _to_shielded_address: String,
    _anchor_bytes: Vec<u8>,
    _target_height: u32,
    _memo: String,
) -> Result<Vec<u8>, ZecError> {
    Err(ZecError::GenericError(
        "Sapling transactions not supported in production mode".into(),
    ))
}

#[cfg(not(feature = "shielded"))]
#[allow(clippy::too_many_arguments)]
pub fn send_sapling_shielded_memo_with_expiry(
    _mnemonic: String,
    _network: Network,
    _notes_to_spend: Vec<SpendableNote>,
    _to_transparent_address: String,
    _to_shielded_address: String,
    _anchor_bytes: Vec<u8>,
    _target_height: u32,
    _memo: String,
    _expiry_height: Option<u32>,
) -> Result<Vec<u8>, ZecError> {
    Err(ZecError::GenericError(
        "Sapling transactions not supported in production mode".into(),
    ))
}

#[cfg(not(feature = "shielded"))]
pub fn decrypt_notes_in_tx(
    _mnemonic: String,
    _network: Network,
    _tx_bytes: Vec<u8>,
    _mined_height: u32,
) -> Result<Vec<DecryptedNote>, ZecError> {
    Err(ZecError::GenericError(
        "Sapling note decryption not supported in production mode".into(),
    ))
}

#[cfg(not(feature = "shielded"))]
pub fn send_from_orchard_to_transparent(
    _mnemonic: String,
    _network: Network,
    _notes_to_spend: Vec<OrchardSpendableNote>,
    _to_transparent_address: String,
    _anchor_bytes: Vec<u8>,
    _target_height: u32,
    _memo: Option<String>,
) -> Result<Vec<u8>, ZecError> {
    Err(ZecError::GenericError(
        "Orchard transactions not supported in production mode".into(),
    ))
}

#[cfg(not(feature = "shielded"))]
#[allow(clippy::too_many_arguments)]
pub fn send_from_orchard_to_transparent_with_expiry(
    _mnemonic: String,
    _network: Network,
    _notes_to_spend: Vec<OrchardSpendableNote>,
    _to_transparent_address: String,
    _anchor_bytes: Vec<u8>,
    _target_height: u32,
    _memo: Option<String>,
    _expiry_height: Option<u32>,
) -> Result<Vec<u8>, ZecError> {
    Err(ZecError::GenericError(
        "Orchard transactions not supported in production mode".into(),
    ))
}

#[cfg(not(feature = "shielded"))]
pub fn decrypt_orchard_notes_in_tx(
    _mnemonic: String,
    _network: Network,
    _tx_bytes: Vec<u8>,
    _mined_height: u32,
) -> Result<Vec<OrchardDecryptedNote>, ZecError> {
    Err(ZecError::GenericError(
        "Orchard note decryption not supported in production mode".into(),
    ))
}

#[cfg(not(feature = "shielded"))]
#[allow(clippy::too_many_arguments)]
pub fn build_orchard_witness_from_blocks(
    _mnemonic: String,
    _network: Network,
    _diversifier: Vec<u8>,
    _value: u64,
    _rseed: Vec<u8>,
    _rho: Vec<u8>,
    _cmx: Vec<u8>,
    _blocks_txs: Vec<Vec<Vec<u8>>>,
    _branch_id_at_anchor: BranchId,
    _expected_root: Option<Vec<u8>>,
) -> Result<OrchardWitnessParts, ZecError> {
    Err(ZecError::GenericError(
        "Orchard witness building not supported in production mode".into(),
    ))
}

#[cfg(not(feature = "shielded"))]
#[allow(clippy::too_many_arguments)]
pub fn send_orchard_shielded_memo(
    _mnemonic: String,
    _network: Network,
    _notes_to_spend: Vec<OrchardSpendableNote>,
    _to_transparent_address: String,
    _to_shielded_address: String,
    _anchor_bytes: Vec<u8>,
    _target_height: u32,
    _memo: String,
) -> Result<Vec<u8>, ZecError> {
    Err(ZecError::GenericError(
        "Orchard transactions not supported in production mode".into(),
    ))
}

#[cfg(not(feature = "shielded"))]
#[allow(clippy::too_many_arguments)]
pub fn send_orchard_shielded_memo_with_expiry(
    _mnemonic: String,
    _network: Network,
    _notes_to_spend: Vec<OrchardSpendableNote>,
    _to_transparent_address: String,
    _to_shielded_address: String,
    _anchor_bytes: Vec<u8>,
    _target_height: u32,
    _memo: String,
    _expiry_height: Option<u32>,
) -> Result<Vec<u8>, ZecError> {
    Err(ZecError::GenericError(
        "Orchard transactions not supported in production mode".into(),
    ))
}

// Stub types for production mode
#[cfg(not(feature = "shielded"))]
pub struct SpendableNote {
    pub diversifier: Vec<u8>,
    pub value: u64,
    pub rseed: Vec<u8>,
    pub zip212: bool,
    pub witness: Vec<u8>,
}

#[cfg(not(feature = "shielded"))]
pub struct DecryptedNote {
    pub diversifier: Vec<u8>,
    pub value: u64,
    pub rseed: Vec<u8>,
    pub zip212: bool,
}

#[cfg(not(feature = "shielded"))]
pub struct WitnessParts {
    pub witness_bytes: Vec<u8>,
    pub anchor_bytes: Vec<u8>,
}

#[cfg(not(feature = "shielded"))]
pub struct OrchardSpendableNote {
    pub diversifier: Vec<u8>,
    pub value: u64,
    pub rseed: Vec<u8>,
    pub rho: Vec<u8>,
    pub witness: Vec<u8>,
    pub cmx: Vec<u8>,
    pub addr_bytes: Vec<u8>,
}

#[cfg(not(feature = "shielded"))]
pub struct OrchardDecryptedNote {
    pub diversifier: Vec<u8>,
    pub value: u64,
    pub rseed: Vec<u8>,
    pub rho: Vec<u8>,
    pub cmx: Vec<u8>,
    pub addr_bytes: Vec<u8>,
}

#[cfg(not(feature = "shielded"))]
pub struct OrchardWitnessParts {
    pub witness_bytes: Vec<u8>,
    pub anchor_bytes: Vec<u8>,
}

// Wrapper function for UniFFI that returns bool.
// Perform the address-type check in all builds (pure validation only).
//
// The wrapper preserves the underlying validation error so callers can
// distinguish between distinct failure modes (malformed address, unsupported
// address type, unified address without a shielded receiver). Previously all
// errors were collapsed to `Ok(false)`, which hid the reason for the rejection
// from the FFI caller.
#[cfg(feature = "uniffi")]
pub fn validate_shielded_source(address: String, network: Network) -> Result<bool, ZecError> {
    crate::addr::validate_shielded_source(&address, &network).map(|()| true)
}

// validate_shielded_source that also accepts ZIP 316 Revision 2 unified
// addresses, dispatched from network version 1.136.0.
#[cfg(feature = "uniffi")]
pub fn validate_shielded_source_v136(address: String, network: Network) -> Result<bool, ZecError> {
    crate::addr::validate_shielded_source_v136(&address, &network).map(|()| true)
}

// Wrapper function for UniFFI
#[cfg(feature = "uniffi")]
pub fn is_transparent_address_v124(address: String, network: Network) -> bool {
    is_transparent_address_v124_impl(&address, &network)
}

// UniFFI wrapper around the Rust reference implementation of the ZIP 302
// shielded-memo decoder, exposed so the Go-side normalizeMemo() can be
// exercised against the same byte vectors as the Rust memo_bytes_to_string()
// used by decrypt_shielded_outputs. This exists purely for equivalence
// testing — no production code path should call it (Least Authority Issue S5
// post-review, Bitol: cross-check Go/Rust normalization to prevent silent
// consensus divergence on crafted shielded memos).
#[cfg(feature = "uniffi")]
pub fn normalize_shielded_memo_reference(raw: Vec<u8>) -> Result<String, ZecError> {
    if raw.len() != 512 {
        return Err(ZecError::GenericError(format!(
            "normalize_shielded_memo_reference expects exactly 512 bytes, got {}",
            raw.len()
        )));
    }
    let mut buf = [0u8; 512];
    buf.copy_from_slice(&raw);
    crate::memo_decrypt::memo_bytes_to_string(&buf)
}

// Wrapper function for UniFFI
#[cfg(feature = "uniffi")]
pub fn is_or_has_transparent_v127(address: String, network: Network) -> Result<bool, ZecError> {
    // feat/tex-zec-new
    is_or_has_transparent_v127_impl(&address, &network)
}

// Wrapper function for UniFFI
#[cfg(feature = "uniffi")]
pub fn is_or_has_transparent_v125(address: String, network: Network) -> Result<bool, ZecError> {
    is_or_has_transparent_v125_impl(&address, &network)
}

// Wrapper function for UniFFI
#[cfg(feature = "uniffi")]
pub fn normalize_address_for_outbound_v127(
    address: String,
    network: Network,
) -> Result<String, ZecError> {
    normalize_address_for_outbound_v127_impl(address, network)
}

// Wrapper function for UniFFI
#[cfg(feature = "uniffi")]
pub fn normalize_address_for_outbound_v130(
    address: String,
    network: Network,
) -> Result<String, ZecError> {
    normalize_address_for_outbound_v130_impl(address, network)
}

// Wrapper function for UniFFI
#[cfg(feature = "uniffi")]
pub fn is_or_has_transparent_v136(address: String, network: Network) -> Result<bool, ZecError> {
    is_or_has_transparent_v136_impl(&address, &network)
}

// Wrapper function for UniFFI
#[cfg(feature = "uniffi")]
pub fn normalize_address_for_outbound_v136(
    address: String,
    network: Network,
) -> Result<String, ZecError> {
    normalize_address_for_outbound_v136_impl(address, network)
}

// Wrapper function for UniFFI
#[cfg(feature = "uniffi")]
pub fn transparent_receiver_for_outbound_v1355(
    address: String,
    network: Network,
) -> Result<String, ZecError> {
    transparent_receiver_for_outbound_v1355_impl(address, network)
}

// Wrapper function for UniFFI
#[cfg(feature = "uniffi")]
pub fn transparent_receiver_for_outbound_v136(
    address: String,
    network: Network,
) -> Result<String, ZecError> {
    transparent_receiver_for_outbound_v136_impl(address, network)
}

pub fn transparent_script(address: String, network: Network) -> Result<String, ZecError> {
    transparent_script_impl(address, network)
}

// Include the code generated by UniFFI based on interface.udl (only when uniffi feature is enabled)
#[cfg(feature = "uniffi")]
uniffi::include_scaffolding!("interface");
