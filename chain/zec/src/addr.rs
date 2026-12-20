use crate::error::ZecError;
use crate::network::Network;
use bitflags::bitflags;
use tracing::{debug, info, warn}; // Import tracing macros
#[cfg(feature = "uniffi")]
use uniffi::{export, Enum};
use zcash_address::unified::Typecode;
use zcash_address::unified::Revision;
use zcash_keys::address::{Address, UnifiedAddress};
use zcash_keys::encoding::AddressCodec;
use crate::addr_v135::{self, Decoded};
use crate::keys::derive_unified_address_components;
use zcash_protocol::consensus::Parameters;

bitflags! {
    /// A set of flags describing the components found in a Unified Address.
    #[derive(Clone, Copy, Debug, PartialEq, Eq)]
    pub struct ComponentFlags: u8 {
        const EMPTY       = 0b0000_0000;
        const TRANSPARENT = 0b0000_0001;
        const SAPLING     = 0b0000_0010;
        const ORCHARD     = 0b0000_0100;
    }
}

/// Helper function
///
/// Inspects a Unified Address and returns a set of flags indicating which
/// component types it contains.
pub fn get_ua_components(ua: &zcash_keys::address::UnifiedAddress) -> ComponentFlags {
    let mut flags = ComponentFlags::EMPTY;

    for typecode in ua.receiver_types() {
        match typecode {
            Typecode::P2PKH | Typecode::P2SH => {
                flags |= ComponentFlags::TRANSPARENT;
            }
            Typecode::SAPLING => {
                flags |= ComponentFlags::SAPLING;
            }
            Typecode::ORCHARD => {
                flags |= ComponentFlags::ORCHARD;
            }
            _ => (), // Ignore unknown types
        }
    }
    flags
}

/// Whether `address` parses as a ZIP 316 unified container of a revision
/// after Revision 0 (the `zu…`/`tu…` encodings).
pub fn is_unified_rev2(address: &str) -> bool {
    use zcash_address::unified::{self, Encoding};
    matches!(unified::Address::decode(address), Ok((_, revision, _)) if revision != Revision::R0)
}

/// Decode with the library the pre-1.136 address rules shipped with (see
/// addr_v135), so the consensus paths gated below 1.136.0 keep its exact
/// accept set: Revision 2 unified addresses do not parse there at all.
fn decode_rev0(network: &Network, address: &str) -> Option<Decoded> {
    addr_v135::decode(network, address)
}

fn get_ua_components_v135(ua: &addr_v135::Unified) -> ComponentFlags {
    let mut flags = ComponentFlags::EMPTY;
    if ua.has_transparent() {
        flags |= ComponentFlags::TRANSPARENT;
    }
    if ua.has_sapling() {
        flags |= ComponentFlags::SAPLING;
    }
    if ua.has_orchard() {
        flags |= ComponentFlags::ORCHARD;
    }
    flags
}

/// v130 rules that also accept ZIP 316 Revision 2 unified addresses (zu…/tu…).
/// Gated at network version 1.136.0 on the Go side.
pub fn validate_address_v136(address: String, network: Network) -> Result<(), ZecError> {
    match Address::decode(&network, &address) {
        Some(Address::Tex(_)) | Some(Address::Transparent(_)) | Some(Address::Sapling(_)) => {
            Ok(())
        }
        Some(Address::Unified(unified_addr)) => {
            let components = get_ua_components(&unified_addr);
            if !components.intersects(ComponentFlags::TRANSPARENT | ComponentFlags::SAPLING) {
                return Err(ZecError::GenericError(format!(
                    "Unified address has only an Orchard receiver; Orchard outputs are disabled from NU6.3 (ZIP 2006): {address}"
                )));
            }
            Ok(())
        }
        None => Err(ZecError::GenericError(format!(
            "Invalid address format or checksum for {network}: {address}"
        ))),
    }
}

/// is_or_has_transparent_v127 that also accepts Revision 2 unified addresses.
/// Gated at network version 1.136.0 on the Go side.
pub fn is_or_has_transparent_v136(address: &str, network: &Network) -> Result<bool, ZecError> {
    match Address::decode(network, address) {
        Some(Address::Tex(_)) | Some(Address::Transparent(_)) => Ok(true),
        Some(Address::Unified(ua)) => Ok(ua
            .transparent()
            .and_then(zcash_keys::address::TransparentReceiver::legacy)
            .is_some()),
        Some(_) => Ok(false),
        None => Err(ZecError::InvalidAddress(format!(
            "Invalid address format or checksum for {:?}",
            network
        ))),
    }
}

// Used only in internal Rust tests
pub fn validate_address_vcur(address: String, network: Network) -> Result<(), ZecError> {
    return validate_address_v130(address, network); // feat/zec-nu63-ironwood
}

pub fn validate_address_v130(address: String, network: Network) -> Result<(), ZecError> {
    // feat/zec-nu63-ironwood
    // Same as v127 except orchard-only unified addresses are rejected: ZIP 2006
    // (NU6.3/Ironwood) makes the Orchard pool spend-only, so an outbound to a UA
    // with no Sapling or transparent receiver becomes unpayable at activation.
    // Rejecting it here keeps MAYAChain from accepting a destination Bifrost can
    // never settle.
    validate_address_v127(address.clone(), network)?;
    if let Some(Decoded::Unified(unified_addr)) = decode_rev0(&network, &address) {
        let components = get_ua_components_v135(&unified_addr);
        if !components.intersects(ComponentFlags::TRANSPARENT | ComponentFlags::SAPLING) {
            return Err(ZecError::GenericError(format!(
                "Unified address has only an Orchard receiver; Orchard outputs are disabled from NU6.3 (ZIP 2006): {address}"
            )));
        }
    }
    Ok(())
}

pub fn validate_address_v127(address: String, network: Network) -> Result<(), ZecError> {
    // feat/tex-zec-new
    let r: Option<Decoded> = decode_rev0(&network, &address);
    // Match on the result of decode
    match r {
        Some(Decoded::Tex(_)) => {
            // accept TEX address as valid
            debug!(addr = %address, kind = "TEX", "Decoded as a valid TEX address");
            Ok(())
        }
        Some(Decoded::P2pkh(_) | Decoded::P2sh(_)) => {
            // transparent address types
            debug!(addr = %address, kind = "Transparent", "Decoded as a valid transparent address");
            Ok(())
        }
        Some(Decoded::Sapling(_)) => {
            // We now support Sapling addresses for receiving
            debug!(addr = %address, kind = "Sapling", "Decoded as a valid Sapling address");
            Ok(())
        }
        Some(Decoded::Unified(unified_addr)) => {
            let components = get_ua_components_v135(&unified_addr);

            // For unified addresses, we need at least one of transparent, sapling, or orchard component
            if components.intersects(
                ComponentFlags::TRANSPARENT | ComponentFlags::SAPLING | ComponentFlags::ORCHARD,
            ) {
                Ok(())
            } else {
                Err(ZecError::GenericError(format!("Unified address without transparent, sapling, or orchard components: {address}")))
            }
        }
        None => {
            // decoding failed entirely (bad format, checksum, etc.)
            Err(ZecError::GenericError(format!(
                "Invalid address format or checksum for {network}: {address}"
            )))
        }
    }
}

pub fn validate_address_v124(address: String, network: Network) -> Result<(), ZecError> {
    let r: Option<Decoded> = decode_rev0(&network, &address);
    // Match on the result of decode
    match r {
        Some(Decoded::Tex(_)) => {
            warn!(addr = %address, "Decoded as TEX address (considered invalid)");
            // treat TEX address as invalid
            Err(ZecError::GenericError(format!(
                "Invalid address type (TEX): {address}"
            )))
        }
        Some(Decoded::P2pkh(_) | Decoded::P2sh(_)) => {
            // transparent address types
            debug!(addr = %address, kind = "Transparent", "Decoded as a valid transparent address");
            Ok(())
        }
        Some(Decoded::Sapling(_)) => {
            // We now support Sapling addresses for receiving
            debug!(addr = %address, kind = "Sapling", "Decoded as a valid Sapling address");
            Ok(())
        }
        Some(Decoded::Unified(unified_addr)) => {
            let components = get_ua_components_v135(&unified_addr);

            // For unified addresses, we need at least one of transparent, sapling, or orchard component
            if components.intersects(
                ComponentFlags::TRANSPARENT | ComponentFlags::SAPLING | ComponentFlags::ORCHARD,
            ) {
                Ok(())
            } else {
                Err(ZecError::GenericError(format!("Unified address without transparent, sapling, or orchard components: {address}")))
            }
        }
        None => {
            // decoding failed entirely (bad format, checksum, etc.)
            Err(ZecError::GenericError(format!(
                "Invalid address format or checksum for {network}: {address}"
            )))
        }
    }
}

pub fn validate_address_v1(address: String, network: Network) -> Result<(), ZecError> {
    // zec-shielded
    let r: Option<Decoded> = decode_rev0(&network, &address);
    // Match on the result of decode
    match r {
        Some(Decoded::Tex(_)) => {
            warn!(addr = %address, "Decoded as TEX address (considered invalid)");
            // treat TEX address as invalid
            Err(ZecError::GenericError(format!(
                "Invalid address type (TEX): {}",
                address
            )))
        }
        Some(Decoded::P2pkh(_) | Decoded::P2sh(_)) => {
            // transparent address types
            debug!(addr = %address, kind = "Transparent", "Decoded as a valid transparent address");
            Ok(())
        }
        Some(_) => {
            debug!(addr = %address, "Decoded as valid but unsupported address");
            Err(ZecError::GenericError(format!(
                "Unsupported address type: {}",
                address
            )))
        }
        None => {
            // decoding failed entirely (bad format, checksum, etc.)
            info!(addr = %address, "Failed to decode address (invalid format/checksum)");
            Err(ZecError::GenericError(format!(
                "Invalid address format or checksum: {}",
                address
            )))
        }
    }
}

// Helper function to determine if an address is transparent
pub fn is_transparent_address_v124(address: &str, network: &Network) -> bool {
    if let Some(addr) = decode_rev0(network, address) {
        match addr {
            Decoded::P2pkh(_) | Decoded::P2sh(_) => true,
            Decoded::Unified(ua) => ua.has_transparent(),
            _ => false,
        }
    } else {
        false
    }
}

// Helper function to check if an address is transparent or has a transparent component
// Returns Ok(true) for:
// - Transparent addresses (t1, t3, tm)
// - TEX addresses
// - Unified addresses with transparent component
// Returns Ok(false) for:
// - Sapling-only addresses
// - Unified addresses without transparent component
// - Orchard-only addresses
// Returns Err for:
// - Invalid addresses
pub fn is_or_has_transparent_v127(address: &str, network: &Network) -> Result<bool, ZecError> {
    // feat/tex-zec-new
    if let Some(addr) = decode_rev0(network, address) {
        let has_transparent = match addr {
            Decoded::Tex(_) | Decoded::P2pkh(_) | Decoded::P2sh(_) => true,
            Decoded::Unified(ua) => ua.has_transparent(),
            _ => false,
        };
        Ok(has_transparent)
    } else {
        Err(ZecError::InvalidAddress(format!(
            "Invalid address format or checksum for {:?}",
            network
        )))
    }
}

// Helper function to check if an address is transparent or has a transparent component
// Returns Ok(true) for:
// - Transparent addresses (t1, t3, tm)
// - Unified addresses with transparent component
// Returns Ok(false) for:
// - Sapling-only addresses
// - Unified addresses without transparent component
// - Orchard-only addresses
// Returns Err for:
// - Invalid addresses
pub fn is_or_has_transparent_v125(address: &str, network: &Network) -> Result<bool, ZecError> {
    if let Some(addr) = decode_rev0(network, address) {
        let has_transparent = match addr {
            Decoded::Tex(_) => {
                return Err(ZecError::InvalidAddress(format!(
                    "Invalid address type (TEX) for {:?}",
                    network
                )))
            }
            Decoded::P2pkh(_) | Decoded::P2sh(_) => true,
            Decoded::Unified(ua) => ua.has_transparent(),
            _ => false,
        };
        Ok(has_transparent)
    } else {
        Err(ZecError::InvalidAddress(format!(
            "Invalid address format or checksum for {:?}",
            network
        )))
    }
}

// Helper function to validate that we can receive transactions from shielded addresses
pub fn validate_shielded_source(address: &str, network: &Network) -> Result<(), ZecError> {
    if let Some(addr) = decode_rev0(network, address) {
        match addr {
            // Any shielded address can send to our transparent addresses
            Decoded::Sapling(_) => Ok(()),
            Decoded::Unified(unified_addr) => {
                let components = get_ua_components_v135(&unified_addr);

                // Unified addresses must have either Sapling or Orchard components
                if components.intersects(ComponentFlags::SAPLING | ComponentFlags::ORCHARD) {
                    Ok(())
                } else {
                    Err(ZecError::GenericError(format!(
                        "Unified address without Sapling or Orchard component: {address}"
                    )))
                }
            }
            _ => Err(ZecError::GenericError(format!(
                "Address is not a supported shielded type: {address}"
            ))),
        }
    } else {
        Err(ZecError::InvalidAddress(address.to_string()))
    }
}

/// validate_shielded_source that also accepts ZIP 316 Revision 2 unified
/// addresses (zu…/tu…). Gated at network version 1.136.0 on the Go side.
pub fn validate_shielded_source_v136(address: &str, network: &Network) -> Result<(), ZecError> {
    if let Some(addr) = Address::decode(network, address) {
        match addr {
            // Any shielded address can send to our transparent addresses
            Address::Sapling(_) => Ok(()),
            Address::Unified(unified_addr) => {
                let components = get_ua_components(&unified_addr);

                // Unified addresses must have either Sapling or Orchard components
                if components.intersects(ComponentFlags::SAPLING | ComponentFlags::ORCHARD) {
                    Ok(())
                } else {
                    Err(ZecError::GenericError(format!(
                        "Unified address without Sapling or Orchard component: {address}"
                    )))
                }
            }
            _ => Err(ZecError::GenericError(format!(
                "Address is not a supported shielded type: {address}"
            ))),
        }
    } else {
        Err(ZecError::InvalidAddress(address.to_string()))
    }
}

/// Normalize a Zcash address to the exact receiver kind the transaction builder will use
/// for outbounds, returning the canonical address string for that receiver on the given
/// network.
///
/// The receiver-selection order is part of MAYAChain consensus (outbound matching
/// compares against the normalized form), so it is versioned and the Go side
/// dispatches on the active network version:
/// - v127 (orchard-first): the pre-NU6.3 order, kept for network versions below
///   1.131.0 so all validators normalize identically during a rolling upgrade.
/// - v130 (sapling-first): the ZIP 2006 order, active from network version 1.131.0.
pub fn normalize_address_for_outbound_v127(
    address: String,
    network: Network,
) -> Result<String, ZecError> {
    normalize_address_for_outbound_v135(address, network, ReceiverOrder::OrchardFirst)
}

/// Sapling-first normalization, gated at network version 1.131.0 on the Go side.
///
/// Selection logic mirrors build_unauthorized_tx/build_ptx, which uses the same
/// Sapling-first order on BOTH sides of the NU6.3 activation so an outbound built
/// just before the boundary still matches an observation processed just after it:
/// - TEX or Transparent: convert/use the transparent receiver
/// - Unified: prefer Sapling, then Transparent, then Orchard as a last resort.
///   ZIP 2006 (NU6.3/Ironwood) makes the Orchard pool spend-only, so outputs to
///   Orchard receivers we don't control become consensus-invalid at activation;
///   Sapling stays payable on both sides of the upgrade. Orchard is only
///   returned for orchard-only UAs, which validate_address_v130 rejects going
///   forward and which stop being payable at NU6.3; keeping the fallback here
///   preserves matching for orchard-only destinations accepted before the reject.
/// - Sapling/Orchard:
///   - with shielded feature: return as-is
///   - without shielded: error (not supported in production)
pub fn normalize_address_for_outbound_v130(
    address: String,
    network: Network,
) -> Result<String, ZecError> {
    normalize_address_for_outbound_v135(address, network, ReceiverOrder::SaplingFirst)
}

/// v130 normalization that also accepts ZIP 316 Revision 2 unified addresses
/// (zu…/tu…), gated at network version 1.136.0 on the Go side. Receiver choice
/// is unchanged: Sapling, then Transparent, then Orchard.
pub fn normalize_address_for_outbound_v136(
    address: String,
    network: Network,
) -> Result<String, ZecError> {
    normalize_address_for_outbound_impl(address, network, ReceiverOrder::SaplingFirst)
}

/// The transparent receiver an outbound to `address` is paid on once MAYAChain
/// disables Sapling outputs (mimir ZECSaplingOutputsDisabled, from network
/// version 1.135.5). ZIP 219 makes a Sapling output funded from a transparent
/// input invalid from NU8, and ZIP 2006 did so for Orchard from NU6.3, so the
/// transparent vault can only pay a transparent receiver:
/// - TEX or transparent: its transparent receiver;
/// - unified: its transparent receiver;
/// - Sapling, or a unified address without a transparent receiver:
///   NonTransparentRefundAddress.
///
/// Decoded with the pre-1.136 library (addr_v135), like
/// normalize_address_for_outbound_v130, which the Go side pairs it with below
/// network version 1.136.0: an address both accept is never refused here for a
/// decoder difference (for example a Revision 0 UA carrying a ZIP 316 metadata
/// item, which the newer decoder rejects).
pub fn transparent_receiver_for_outbound_v1355(
    address: String,
    network: Network,
) -> Result<String, ZecError> {
    let addr = match decode_rev0(&network, &address) {
        Some(a) => a,
        None => return Err(ZecError::InvalidAddress(address)),
    };
    match addr {
        Decoded::Unified(ua) => addr_v135::components(&ua, &network)?
            .transparent
            .ok_or(ZecError::NonTransparentRefundAddress(address)),
        Decoded::Sapling(_) => Err(ZecError::NonTransparentRefundAddress(address)),
        single => addr_v135::encode_single(&single, &network)
            .ok_or_else(|| ZecError::GenericError("TEX/transparent address missing payload".into())),
    }
}

/// transparent_receiver_for_outbound_v1355 under the 1.136 address rules
/// (zcash_keys decoder, ZIP 316 Revision 2 unified addresses), paired with
/// normalize_address_for_outbound_v136 from network version 1.136.0. Only a
/// P2PKH or P2SH receiver counts, as in derive_unified_address_components.
pub fn transparent_receiver_for_outbound_v136(
    address: String,
    network: Network,
) -> Result<String, ZecError> {
    let addr = match Address::decode(&network, &address) {
        Some(a) => a,
        None => return Err(ZecError::InvalidAddress(address)),
    };
    match addr {
        Address::Tex(_) | Address::Transparent(_) => {
            let t = addr
                .to_transparent_address()
                .ok_or_else(|| ZecError::GenericError("TEX/transparent address missing payload".into()))?;
            Ok(Address::Transparent(t).to_zcash_address(&network).to_string())
        }
        Address::Sapling(_) => Err(ZecError::NonTransparentRefundAddress(address)),
        Address::Unified(u) => u
            .transparent()
            .and_then(zcash_keys::address::TransparentReceiver::legacy)
            .map(|t| t.encode(&network))
            .ok_or(ZecError::NonTransparentRefundAddress(address)),
    }
}

/// The v127/v130 normalization of the v1.135.0 library: decoded and
/// re-encoded with the crates it shipped with (see addr_v135).
fn normalize_address_for_outbound_v135(
    address: String,
    network: Network,
    order: ReceiverOrder,
) -> Result<String, ZecError> {
    let addr = match decode_rev0(&network, &address) {
        Some(a) => a,
        None => return Err(ZecError::InvalidAddress(address)),
    };
    let ua = match addr {
        Decoded::Unified(u) => u,
        single => {
            return addr_v135::encode_single(&single, &network)
                .ok_or_else(|| ZecError::GenericError("TEX/transparent address missing payload".into()))
        }
    };
    let comps = addr_v135::components(&ua, &network)?;
    let ordered = match order {
        ReceiverOrder::OrchardFirst => [comps.orchard, comps.sapling, comps.transparent],
        // ZIP 2006: prefer receivers that remain payable after NU6.3.
        ReceiverOrder::SaplingFirst => [comps.sapling, comps.transparent, comps.orchard],
    };
    ordered
        .into_iter()
        .flatten()
        .next()
        .ok_or_else(|| ZecError::GenericError("Unified address has no usable receiver".into()))
}

enum ReceiverOrder {
    OrchardFirst, // v127: pre-NU6.3 builder order
    SaplingFirst, // v130: ZIP 2006 order, builder order from NU6.3
}

fn normalize_address_for_outbound_impl(
    address: String,
    network: Network,
    order: ReceiverOrder,
) -> Result<String, ZecError> {
    let addr = match Address::decode(&network, &address) {
        Some(a) => a,
        None => return Err(ZecError::InvalidAddress(address)),
    };

    match addr {
        Address::Tex(_) | Address::Transparent(_) => {
            let t = addr
                .to_transparent_address()
                .ok_or_else(|| ZecError::GenericError("TEX/transparent address missing payload".into()))?;
            Ok(Address::Transparent(t).to_zcash_address(&network).to_string())
        }
        // Return canonical Sapling address string
        Address::Sapling(s) => Ok(s.encode(&network)),
        Address::Unified(u) => {
            // Use the existing helper to construct canonical receiver strings
            let comps = derive_unified_address_components(u.encode(&network), network)?;
            match order {
                ReceiverOrder::OrchardFirst => {
                    if let Some(o) = comps.orchard {
                        return Ok(o);
                    }
                    if let Some(s) = comps.sapling {
                        return Ok(s);
                    }
                    if let Some(t) = comps.transparent {
                        return Ok(t);
                    }
                }
                ReceiverOrder::SaplingFirst => {
                    // ZIP 2006: prefer receivers that remain payable after NU6.3.
                    if let Some(s) = comps.sapling {
                        return Ok(s);
                    }
                    if let Some(t) = comps.transparent {
                        return Ok(t);
                    }
                    // Last resort: orchard-only UAs. Payable only until NU6.3 activation.
                    if let Some(o) = comps.orchard {
                        return Ok(o);
                    }
                }
            }
            Err(ZecError::GenericError("Unified address has no usable receiver".into()))
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const TEX_BYTES: [u8; 20] = [
        0x10, 0x32, 0x54, 0x76, 0x98, 0xba, 0xdc, 0xfe, 0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd,
        0xef, 0x11, 0x33, 0x55, 0x77,
    ];
    const TEX_MAIN_BECH32: &str = "tex1s2rt77ggv6q989lr49rkgzmh5slsksa9khdgte";
    const TEX_TEST_BECH32: &str = "textest1qyqszqgpqyqszqgpqyqszqgpqyqszqgpfcjgfy";

    fn tex_string(network: Network) -> String {
        let addr = Address::Tex(TEX_BYTES);
        addr.to_zcash_address(&network).to_string()
    }

    #[test]
    fn tex_addresses_are_supported_in_v127() {
        // feat/tex-zec-new
        let network_main = Network::Main;
        let network_test = Network::Test;

        let main_tex = tex_string(network_main);
        assert!(validate_address_v127(main_tex.clone(), network_main).is_ok());
        assert!(is_or_has_transparent_v127(&main_tex, &network_main)
            .expect("mainnet TEX address should decode"));

        let test_tex = tex_string(network_test);
        assert!(validate_address_v127(test_tex.clone(), network_test).is_ok());
        assert!(is_or_has_transparent_v127(&test_tex, &network_test)
            .expect("testnet TEX address should decode"));
    }

    // TODO: Remove on hardfork
    #[test]
    fn tex_addresses_fail_legacy_validators() {
        let network = Network::Main;
        let tex_addr = tex_string(network);

        assert!(
            validate_address_v124(tex_addr.clone(), network).is_err(),
            "v1.24 validator must continue rejecting TEX addresses"
        );
        assert!(
            validate_address_v1(tex_addr.clone(), network).is_err(),
            "v1 validator must continue rejecting TEX addresses"
        );
        assert!(
            !is_transparent_address_v124(&tex_addr, &network),
            "legacy transparent helper must continue treating TEX as non-transparent"
        );
    }

    #[test]
    fn tex_bech32_strings_round_trip() {
        let decoded_main =
            Address::decode(&Network::Main, TEX_MAIN_BECH32).expect("mainnet TEX string decodes");
        let main_bytes = match decoded_main {
            Address::Tex(bytes) => bytes,
            other => panic!("unexpected variant for mainnet TEX string: {other:?}"),
        };
        assert_eq!(
            Address::Tex(main_bytes)
                .to_zcash_address(&Network::Main)
                .to_string(),
            TEX_MAIN_BECH32
        );

        let decoded_test =
            Address::decode(&Network::Test, TEX_TEST_BECH32).expect("testnet TEX string decodes");
        let test_bytes = match decoded_test {
            Address::Tex(bytes) => bytes,
            other => panic!("unexpected variant for testnet TEX string: {other:?}"),
        };
        assert_eq!(
            Address::Tex(test_bytes)
                .to_zcash_address(&Network::Test)
                .to_string(),
            TEX_TEST_BECH32
        );
    }

    #[test]
    fn normalize_for_outbound_tex_to_transparent() {
        // TEX handling is version-independent: both variants convert to transparent.
        let tex_addr = tex_string(Network::Regtest);
        let norm = normalize_address_for_outbound_v130(tex_addr.clone(), Network::Regtest)
            .expect("normalize tex");
        assert!(norm.starts_with("tm"), "expected regtest transparent, got {norm}");
        let norm127 = normalize_address_for_outbound_v127(tex_addr, Network::Regtest)
            .expect("normalize tex v127");
        assert_eq!(norm, norm127);
    }

    #[test]
    fn normalize_for_outbound_unified_prefers_sapling() {
        // UA with orchard+sapling+transparent from Go tests. ZIP 2006 (NU6.3):
        // the Orchard receiver stops being payable, so Sapling is preferred.
        let ua = "uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04".to_string();
        let norm = normalize_address_for_outbound_v130(ua, Network::Regtest);
        assert!(norm.is_ok());
        let v = norm.unwrap();
        assert!(v.starts_with("zregtestsapling1"), "expected sapling receiver, got {v}");
    }

    #[test]
    fn normalize_for_outbound_v127_prefers_orchard() {
        // Same multi-receiver UA under the pre-1.131.0 (v127) rules: Orchard wins,
        // matching what pre-upgrade binaries compute during a rolling upgrade.
        let ua = "uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04".to_string();
        let comps = derive_unified_address_components(ua.clone(), Network::Regtest)
            .expect("derive components");
        let orchard = comps.orchard.expect("fixture has an orchard receiver");
        let norm = normalize_address_for_outbound_v127(ua, Network::Regtest)
            .expect("normalize v127");
        assert_eq!(norm, orchard, "v127 must keep the orchard-first order");
        assert!(
            !norm.starts_with("zregtestsapling1"),
            "v127 must not select the sapling receiver, got {norm}"
        );
    }

    #[test]
    fn normalize_for_outbound_unified_sapling_only() {
        // UA with sapling-only: both versions agree.
        let ua = "uregtest1yza8lfdp5l0gfek92x8kjztdg2a385re8kvx80apfwy6ymy77xjx2gwf0f8llgpdmhrk4tvkzw6du9mmz6lvrufaw0r6f66wys5grjq0".to_string();
        let norm = normalize_address_for_outbound_v130(ua.clone(), Network::Regtest);
        assert!(norm.is_ok());
        let v = norm.unwrap();
        assert!(v.starts_with("zregtestsapling1"), "expected sapling address, got {v}");
        let v127 = normalize_address_for_outbound_v127(ua, Network::Regtest)
            .expect("normalize v127");
        assert_eq!(v, v127);
    }

    #[test]
    fn normalize_for_outbound_orchard_only_same_in_both_versions() {
        // Orchard-only UAs normalize to the same (orchard) receiver in v127 and
        // v130, so grandfathered orchard-only outbounds keep matching across the
        // version flip.
        let v127 = normalize_address_for_outbound_v127(ORCHARD_ONLY_UA.to_string(), Network::Regtest)
            .expect("normalize orchard-only v127");
        let v130 = normalize_address_for_outbound_v130(ORCHARD_ONLY_UA.to_string(), Network::Regtest)
            .expect("normalize orchard-only v130");
        assert_eq!(v127, v130);
    }

    // Orchard-only UA (regtest), same fixture as the Go binding tests.
    const ORCHARD_ONLY_UA: &str = "uregtest1ms0jtdhsyhmw4x0askw25skdwppmch2tsrxc8qdjphdxcyaa3af44436c5venzdvsh2myc9rczd96ud4h9v8a5muhsl4h7fqycp5zt9l";

    #[test]
    fn orchard_only_ua_rejected_from_v130() {
        // ZIP 2006 (NU6.3): the Orchard pool becomes spend-only, so a UA with
        // no Sapling or transparent receiver can never be paid after activation.
        let err = validate_address_v130(ORCHARD_ONLY_UA.to_string(), Network::Regtest)
            .expect_err("orchard-only UA must be rejected from v130");
        assert!(
            format!("{err}").contains("Orchard"),
            "unexpected error: {err}"
        );
        assert!(validate_address_vcur(ORCHARD_ONLY_UA.to_string(), Network::Regtest).is_err());

        // Prior versions keep their historical behavior.
        assert!(validate_address_v127(ORCHARD_ONLY_UA.to_string(), Network::Regtest).is_ok());
        assert!(validate_address_v124(ORCHARD_ONLY_UA.to_string(), Network::Regtest).is_ok());
    }

    #[test]
    fn mixed_ua_still_accepted_in_v130() {
        // A UA that also carries a Sapling receiver stays payable (Sapling-first).
        let mixed = "uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04";
        assert!(validate_address_v130(mixed.to_string(), Network::Regtest).is_ok());

        let sapling_only = "uregtest1yza8lfdp5l0gfek92x8kjztdg2a385re8kvx80apfwy6ymy77xjx2gwf0f8llgpdmhrk4tvkzw6du9mmz6lvrufaw0r6f66wys5grjq0";
        assert!(validate_address_v130(sapling_only.to_string(), Network::Regtest).is_ok());
    }

    const MIXED_UA: &str = "uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04";

    // Revision 2 encodings of MIXED_UA's receivers, pinned so the Go vectors and
    // the pre-1.136 library build can be checked against the same strings.
    // tu…: transparent + sapling + orchard. zu…: sapling + orchard only.
    const MIXED_UA_R2_TU: &str = "turegtest1c52r28z24tmqjnj2lnaurve72wu0gf47zuz4e6d294vf6v7wvz7kp6zqhyn9xzy94kljwdz30ljllrmvev3r9y7femw60a4lkkvvcmg0puwkdkcclvqxfsuyxxvc074v68szm0excyhn63nw2vz9zllvv3ql0j5ss70euaeql0lvq8a0u84e5nk62uyc89z5u0uhxtjgt2e9ggks95l";
    const MIXED_UA_R2_ZU: &str = "zuregtest1u7r9cawfwhseyp6ygw6a929yex9vdk0ya9mwcsnmd95y4lw47qj7r6nzwd0q37t58j7588mekek2j8l2ss2vsythh703d88rl7agfawl4d9mwum80ejz8hvwufxuwa249np7hzqwz60md6zxs2epp3mjtnfj87zucm4kth6s05t7y5yk";

    fn rev2_encode(ua: &str, keep_transparent: bool) -> String {
        use zcash_address::unified::{self, Container, Encoding, Receiver};
        use zcash_protocol::consensus::NetworkType;
        let (net, revision, decoded) = unified::Address::decode(ua).expect("decode R0 fixture");
        assert_eq!(net, NetworkType::Regtest);
        assert_eq!(revision, Revision::R0);
        let items = decoded
            .items()
            .into_iter()
            .filter(|r| keep_transparent || !matches!(r, Receiver::P2pkh(_) | Receiver::P2sh(_)))
            .map(unified::Uitem::Data)
            .collect();
        unified::Address::try_from_items(Revision::R2, items)
            .expect("R2 container")
            .encode(&NetworkType::Regtest)
    }

    #[test]
    fn rev2_vectors_are_pinned() {
        let tu = rev2_encode(MIXED_UA, true);
        let zu = rev2_encode(MIXED_UA, false);
        println!("tu={tu}\nzu={zu}");
        assert_eq!(tu, MIXED_UA_R2_TU);
        assert_eq!(zu, MIXED_UA_R2_ZU);
        assert!(is_unified_rev2(&tu) && is_unified_rev2(&zu));
        assert!(!is_unified_rev2(MIXED_UA));
    }

    #[test]
    fn rev2_rejected_by_pre_v136_paths() {
        let n = Network::Regtest;
        for a in [MIXED_UA_R2_TU, MIXED_UA_R2_ZU] {
            assert!(validate_address_v1(a.to_string(), n.clone()).is_err(), "v1 accepted {a}");
            assert!(validate_address_v124(a.to_string(), n.clone()).is_err(), "v124 accepted {a}");
            assert!(validate_address_v127(a.to_string(), n.clone()).is_err(), "v127 accepted {a}");
            assert!(validate_address_v130(a.to_string(), n.clone()).is_err(), "v130 accepted {a}");
            assert!(validate_address_vcur(a.to_string(), n.clone()).is_err(), "vcur accepted {a}");
            assert!(!is_transparent_address_v124(a, &n));
            assert!(is_or_has_transparent_v125(a, &n).is_err());
            assert!(is_or_has_transparent_v127(a, &n).is_err());
            assert!(validate_shielded_source(a, &n).is_err());
            assert!(validate_shielded_source_v136(a, &n).is_ok(), "v136 shielded source rejected {a}");
            assert!(normalize_address_for_outbound_v127(a.to_string(), n.clone()).is_err());
            assert!(normalize_address_for_outbound_v130(a.to_string(), n.clone()).is_err());
        }
    }

    #[test]
    fn rev2_accepted_from_v136() {
        let n = Network::Regtest;
        for a in [MIXED_UA_R2_TU, MIXED_UA_R2_ZU] {
            assert!(validate_address_v136(a.to_string(), n.clone()).is_ok(), "v136 rejected {a}");
        }
        assert!(is_or_has_transparent_v136(MIXED_UA_R2_TU, &n).unwrap());
        assert!(!is_or_has_transparent_v136(MIXED_UA_R2_ZU, &n).unwrap());

        // Same receivers, so v136 normalizes the R2 strings to the receiver v130
        // picks for the R0 encoding.
        let r0 = normalize_address_for_outbound_v130(MIXED_UA.to_string(), n.clone()).unwrap();
        assert!(r0.starts_with("zregtestsapling1"));
        for a in [MIXED_UA_R2_TU, MIXED_UA_R2_ZU] {
            assert_eq!(normalize_address_for_outbound_v136(a.to_string(), n.clone()).unwrap(), r0);
        }
    }

    #[test]
    fn rev0_verdicts_unchanged_in_v136() {
        let n = Network::Regtest;
        let sapling_only = "uregtest1yza8lfdp5l0gfek92x8kjztdg2a385re8kvx80apfwy6ymy77xjx2gwf0f8llgpdmhrk4tvkzw6du9mmz6lvrufaw0r6f66wys5grjq0";
        let corpus = [
            MIXED_UA.to_string(),
            sapling_only.to_string(),
            ORCHARD_ONLY_UA.to_string(),
            tex_string(n.clone()),
            "not-an-address".to_string(),
            MIXED_UA[..MIXED_UA.len() - 1].to_string(),
        ];
        for a in corpus {
            assert_eq!(
                validate_address_v136(a.clone(), n.clone()).is_ok(),
                validate_address_v130(a.clone(), n.clone()).is_ok(),
                "validate verdict differs for {a}"
            );
            assert_eq!(
                is_or_has_transparent_v136(&a, &n).ok(),
                is_or_has_transparent_v127(&a, &n).ok(),
                "transparent verdict differs for {a}"
            );
            assert_eq!(
                validate_shielded_source_v136(&a, &n).is_ok(),
                validate_shielded_source(&a, &n).is_ok(),
                "shielded source verdict differs for {a}"
            );
            assert_eq!(
                normalize_address_for_outbound_v136(a.clone(), n.clone()).ok(),
                normalize_address_for_outbound_v130(a.clone(), n.clone()).ok(),
                "normalize differs for {a}"
            );
        }
    }

    /// A Revision 0 UA with a trailing item of typecode `tc`, encoded with the
    /// v1.135.0 crates.
    fn rev0_with_item(ua: &str, tc: u32) -> String {
        use zcash_address_v135::unified::{self, Container, Encoding};
        let (net, decoded) = unified::Address::decode(ua).expect("decode R0 fixture");
        let mut items = decoded.items();
        items.push(unified::Receiver::Unknown { typecode: tc, data: vec![1, 2, 3, 4] });
        unified::Address::try_from_items(items).expect("build").encode(&net)
    }

    // The NU7-capable decoder rejects R0 UAs carrying a ZIP 316 MUST-understand
    // metadata item (0xE0..=0xFC); the v1.135.0 library accepted them, so every
    // rule below 1.136.0 must too or old and new binaries split on them.
    #[test]
    fn rev0_metadata_items_keep_v135_verdicts_below_v136() {
        let n = Network::Regtest;
        for tc in [0xE0, 0xE1, 0xE2, 0xFC] {
            let a = rev0_with_item(MIXED_UA, tc);
            assert!(validate_address_v1(a.clone(), n).is_err(), "{tc:#x}: v1 rejects UAs");
            assert!(validate_address_v124(a.clone(), n).is_ok(), "{tc:#x}: v124");
            assert!(validate_address_v127(a.clone(), n).is_ok(), "{tc:#x}: v127");
            assert!(validate_address_v130(a.clone(), n).is_ok(), "{tc:#x}: v130");
            assert!(is_or_has_transparent_v125(&a, &n).is_ok(), "{tc:#x}: v125");
            assert!(is_or_has_transparent_v127(&a, &n).is_ok(), "{tc:#x}: v127 transparent");
            assert!(validate_shielded_source(&a, &n).is_ok(), "{tc:#x}: shielded source");
            assert_eq!(
                normalize_address_for_outbound_v130(a.clone(), n).ok(),
                normalize_address_for_outbound_v130(MIXED_UA.to_string(), n).ok(),
                "{tc:#x}: v130 normalizes to the same receiver"
            );
            assert_eq!(
                normalize_address_for_outbound_v127(a.clone(), n).ok(),
                normalize_address_for_outbound_v127(MIXED_UA.to_string(), n).ok(),
                "{tc:#x}: v127 normalizes to the same receiver"
            );
            // From 1.136.0 the new decoder's ZIP 316 rules apply.
            assert!(validate_address_v136(a.clone(), n).is_err(), "{tc:#x}: v136");
        }
    }

    // The transparent receiver of a Revision 0 UA with a ZIP 316 metadata item
    // is extracted below 1.136.0, where the address is valid; the newer decoder
    // used from 1.136.0 rejects the address altogether.
    #[test]
    fn transparent_receiver_follows_the_versioned_decoder() {
        let n = Network::Regtest;
        let t = transparent_receiver_for_outbound_v1355(MIXED_UA.to_string(), n).expect("rev0 UA");
        assert!(t.starts_with("tm"), "transparent receiver, got {t}");
        assert_eq!(transparent_receiver_for_outbound_v136(MIXED_UA.to_string(), n).unwrap(), t);
        assert_eq!(transparent_receiver_for_outbound_v136(MIXED_UA_R2_TU.to_string(), n).unwrap(), t);
        assert!(transparent_receiver_for_outbound_v1355(MIXED_UA_R2_TU.to_string(), n).is_err());
        assert!(matches!(
            transparent_receiver_for_outbound_v136(MIXED_UA_R2_ZU.to_string(), n),
            Err(ZecError::NonTransparentRefundAddress(_))
        ));
        for tc in [0xE0, 0xE1, 0xE2, 0xFC] {
            let a = rev0_with_item(MIXED_UA, tc);
            assert_eq!(transparent_receiver_for_outbound_v1355(a.clone(), n).unwrap(), t, "{tc:#x}");
            assert!(transparent_receiver_for_outbound_v136(a.clone(), n).is_err(), "{tc:#x}");
            assert!(derive_unified_address_components(a, n).is_err(), "{tc:#x}: newer decoder");
        }
        // A transparent address is itself; a Sapling address has no receiver.
        assert_eq!(transparent_receiver_for_outbound_v1355(t.clone(), n).unwrap(), t);
        assert_eq!(transparent_receiver_for_outbound_v136(t.clone(), n).unwrap(), t);
        let sapling = normalize_address_for_outbound_v130(MIXED_UA.to_string(), n).unwrap();
        assert!(sapling.starts_with("zregtestsapling1"));
        for f in [transparent_receiver_for_outbound_v1355, transparent_receiver_for_outbound_v136] {
            assert!(matches!(f(sapling.clone(), n), Err(ZecError::NonTransparentRefundAddress(_))));
            assert!(matches!(f("bogus".into(), n), Err(ZecError::InvalidAddress(_))));
        }
    }
}
