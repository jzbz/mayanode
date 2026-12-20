use crate::error::ZecError;
use crate::network::Network;

// Common imports (both build modes)
use bip0039::{English, Mnemonic};
use bip32::ChildNumber;
use ripemd::{Digest as RipemdDigest, Ripemd160};
use secp256k1::Secp256k1;
use sha2::{Digest as ShaDigest, Sha256};
use std::convert::TryFrom;
use zcash_address::unified::{self, Container, Encoding as _};
use zcash_keys::address::{Address as KeysAddress, UnifiedAddress};
use zcash_keys::encoding::AddressCodec;
use zcash_keys::keys::{UnifiedFullViewingKey, UnifiedIncomingViewingKey, UnifiedSpendingKey};
use zip32::AccountId;
use zcash_protocol::consensus::{BranchId as ZcashBranchId, Parameters};
use zcash_transparent::address::TransparentAddress;
use zcash_keys::address::TransparentReceiver;
use zcash_keys::keys::transparent::NonHardenedChildIndex;

// Shielded address helpers only needed when shielded is enabled
use zcash_keys::address::Address as ZcashAddress;
use zcash_keys::keys::{ReceiverRequirement::*, UnifiedAddressRequest};

#[derive(Clone, Copy, Debug)]
pub enum BranchId {
    Overwinter,
    Sapling,
    Blossom,
    Heartwood,
    Canopy,
    NU5,
    NU6,
    NU6_1,
    NU6_2,
    NU6_3,
}

// Use the UDL-generated enum `BranchId` (same module as your other UDL types)
impl From<BranchId> for ZcashBranchId {
    fn from(b: BranchId) -> Self {
        use ZcashBranchId as Z;
        match b {
            BranchId::Overwinter => Z::Overwinter,
            BranchId::Sapling => Z::Sapling,
            BranchId::Blossom => Z::Blossom,
            BranchId::Heartwood => Z::Heartwood,
            BranchId::Canopy => Z::Canopy,
            BranchId::NU5 => Z::Nu5,
            BranchId::NU6 => Z::Nu6,
            BranchId::NU6_1 => Z::Nu6_1,
            BranchId::NU6_2 => Z::Nu6_2,
            BranchId::NU6_3 => Z::Nu6_3,
        }
    }
}

impl TryFrom<ZcashBranchId> for BranchId {
    type Error = ZecError;
    fn try_from(z: ZcashBranchId) -> Result<Self, ZecError> {
        use ZcashBranchId as Z;
        Ok(match z {
            Z::Overwinter => BranchId::Overwinter,
            Z::Sapling => BranchId::Sapling,
            Z::Blossom => BranchId::Blossom,
            Z::Heartwood => BranchId::Heartwood,
            Z::Canopy => BranchId::Canopy,
            Z::Nu5 => BranchId::NU5,
            Z::Nu6 => BranchId::NU6,
            Z::Nu6_1 => BranchId::NU6_1,
            Z::Nu6_2 => BranchId::NU6_2,
            Z::Nu6_3 => BranchId::NU6_3,
            // Sprout (and any future branch this build doesn't know) has no
            // FFI representation; callers only pass post-Overwinter heights.
            other => {
                return Err(ZecError::GenericError(format!(
                    "consensus branch {other:?} has no FFI BranchId representation"
                )))
            }
        })
    }
}

/// Consensus branch id in effect at `height` on `network`, per the activation
/// schedule compiled into librustzcash. The Go signer uses this to detect a
/// checkpoint whose target height maps to a different branch than the next
/// block (tip + 1): such a checkpoint can never be mined and must be discarded
/// and rebuilt (ZIP-244 commits the branch id into the txid and sighashes).
pub fn branch_id_for_height(height: u32, network: Network) -> Result<BranchId, ZecError> {
    use zcash_protocol::consensus::BlockHeight;
    BranchId::try_from(ZcashBranchId::for_height(
        &network,
        BlockHeight::from_u32(height),
    ))
}

/// Numeric consensus branch ID encoded in a v5 transaction header. This is
/// deliberately separate from the UniFFI BranchId enum discriminant.
pub fn branch_id_value_for_height(height: u32, network: Network) -> Result<u32, ZecError> {
    use zcash_protocol::consensus::BlockHeight;
    Ok(u32::from(ZcashBranchId::for_height(
        &network,
        BlockHeight::from_u32(height),
    )))
}

pub struct ZecAccount {
    pub private_key: Vec<u8>,
    pub public_key: Vec<u8>,
    pub index: u32,
    pub transparent: String,
    pub tex: String,
    pub sapling: String,
    pub orchard: String,
    pub unified: String,
}

#[derive(Clone, Debug)]
pub struct UnifiedAddressComponents {
    pub unified: String,
    pub transparent: Option<String>,
    pub tex: Option<String>,
    pub sapling: Option<String>,
    pub orchard: Option<String>,
}

#[derive(Clone, Debug)]
pub struct InboundShieldedInfo {
    pub ua: String,
    pub sapling_receiver: String,
    pub orchard_receiver: String,
    /// Bech32m-encoded Unified Incoming Viewing Key (prefix `uivk...`, see ZIP-316).
    pub uivk: String,
    /// Hex-encoded 64-byte Sapling incoming viewing key (32-byte diversifier key || 32-byte scalar), lowercase.
    pub sapling_ivk: String,
    /// Hex-encoded 64-byte Orchard incoming viewing key (32-byte diversifier key || 32-byte scalar), lowercase.
    pub orchard_ivk: String,
}

#[derive(Clone, Debug)]
pub struct ShieldedIvks {
    pub sapling_ivk: String,
    pub orchard_ivk: String,
}

pub fn shielded_features_enabled() -> bool {
    cfg!(feature = "shielded")
}

pub fn derive_unified_address_components(
    unified_address: String,
    network: Network,
) -> Result<UnifiedAddressComponents, ZecError> {
    let ua = UnifiedAddress::decode(&network, &unified_address)
        .map_err(|_| ZecError::GenericError("failed to decode unified address".into()))?;

    // Only P2PKH/P2SH receivers count; a post-quantum P2SH receiver is not
    // payable by this signer and older libraries did not decode it.
    let transparent = ua
        .transparent()
        .and_then(TransparentReceiver::legacy)
        .map(|t| t.encode(&network));
    let tex = ua.transparent().and_then(TransparentReceiver::legacy).and_then(|t| match t {
        TransparentAddress::PublicKeyHash(pkh) => Some(
            KeysAddress::Tex(*pkh)
                .to_zcash_address(&network)
                .to_string(),
        ),
        _ => None,
    });

    let sapling = ua.sapling().map(|s| s.encode(&network));

    let orchard = ua
        .orchard()
        .map(|o| {
            UnifiedAddress::from_receivers(Some(*o), None, None, None, None)
                .ok_or_else(|| ZecError::GenericError("failed to construct Orchard-only UA".into()))
                .map(|only_orchard| ZcashAddress::Unified(Box::new(only_orchard)).encode(&network))
        })
        .transpose()?;

    Ok(UnifiedAddressComponents {
        unified: ua.encode(&network),
        transparent,
        tex,
        sapling,
        orchard,
    })
}

pub fn build_unified_address_from_components(
    components: UnifiedAddressComponents,
    network: Network,
) -> Result<String, ZecError> {
    fn parse_transparent_receiver(
        value: &str,
        network: &Network,
    ) -> Result<TransparentAddress, ZecError> {
        match TransparentAddress::decode(network, value) {
            Ok(addr) => Ok(addr),
            Err(_) => {
                let decoded =
                    zcash_keys::address::Address::decode(network, value).ok_or_else(|| {
                        ZecError::InvalidAddress(value.to_string())
                    })?;
                decoded.to_transparent_address().ok_or_else(|| {
                    ZecError::GenericError(
                        "provided address is missing a transparent receiver".into(),
                    )
                })
            }
        }
    }

    let sapling_receiver = match components.sapling.as_ref() {
        Some(value) => {
            let decoded =
                zcash_keys::address::Address::decode(&network, value).ok_or_else(|| {
                    ZecError::InvalidAddress(value.clone())
                })?;
            match decoded {
                zcash_keys::address::Address::Sapling(addr) => Some(*addr),
                zcash_keys::address::Address::Unified(ua) => {
                    let receiver = ua.sapling().copied().ok_or_else(|| {
                        ZecError::GenericError(
                            "provided unified address is missing a Sapling receiver".into(),
                        )
                    })?;
                    Some(receiver)
                }
                _ => {
                    return Err(ZecError::GenericError(
                        "sapling component must be a Sapling or Unified address".into(),
                    ))
                }
            }
        }
        None => None,
    };

    let orchard_receiver = match components.orchard.as_ref() {
        Some(value) => {
            let decoded =
                zcash_keys::address::Address::decode(&network, value).ok_or_else(|| {
                    ZecError::InvalidAddress(value.clone())
                })?;
            match decoded {
                zcash_keys::address::Address::Unified(ua) => {
                    let receiver = ua.orchard().copied().ok_or_else(|| {
                        ZecError::GenericError(
                            "provided unified address is missing an Orchard receiver".into(),
                        )
                    })?;
                    Some(receiver)
                }
                _ => {
                    return Err(ZecError::GenericError(
                        "orchard component must be an Orchard-only Unified address".into(),
                    ))
                }
            }
        }
        None => None,
    };

    if orchard_receiver.is_none() && sapling_receiver.is_none() {
        return Err(ZecError::GenericError(
            "Unified addresses require at least one Sapling or Orchard receiver".into(),
        ));
    }

    let transparent_receiver = if let Some(value) = components.transparent.as_ref() {
        Some(parse_transparent_receiver(value, &network)?)
    } else if let Some(value) = components.tex.as_ref() {
        Some(parse_transparent_receiver(value, &network)?)
    } else {
        None
    };

    let ua = UnifiedAddress::from_receivers(
        orchard_receiver,
        sapling_receiver,
        transparent_receiver,
        None,
        None,
    )
    .ok_or_else(|| {
        ZecError::GenericError("failed to construct unified address from components".into())
    })?;

    Ok(ua.encode(&network))
}

pub fn derive_account_from_mnemonic(
    mnemonic: String,
    network: Network,
) -> Result<ZecAccount, ZecError> {
    // --- Mnemonic to Seed Conversion ---
    let mnemonic = Mnemonic::<English>::from_phrase(&mnemonic)
        .map_err(|e| ZecError::GenericError(e.to_string()))?;
    let seed_array = mnemonic.to_seed("");
    let seed_bytes = seed_array.to_vec();

    // --- Derive Unified Keys and Find Correct Diversifier Index ---
    let usk = UnifiedSpendingKey::from_seed(&network, &seed_bytes, AccountId::try_from(0).unwrap())
        .map_err(|e| ZecError::GenericError(format!("Failed to derive USK: {e}")))?;
    let uivk = usk
        .to_unified_full_viewing_key()
        .to_unified_incoming_viewing_key();
    let request = UnifiedAddressRequest::unsafe_custom(
        Require, // Orchard
        Require, // Sapling
        Require, // Transparent (P2PKH)
    );

    let (unified_addr, diversifier_index) = uivk
        .default_address(request)
        .map_err(|e| ZecError::GenericError(format!("Failed to find default UA: {e}")))?;

    // --- Extract All Address Strings from the Unified Address ---
    let transparent = unified_addr
        .transparent()
        .and_then(TransparentReceiver::legacy)
        .map(|t| t.encode(&network))
        .unwrap_or_default();
    let tex = unified_addr
        .transparent()
        .and_then(TransparentReceiver::legacy)
        .and_then(|t| match t {
            TransparentAddress::PublicKeyHash(pkh) => Some(
                KeysAddress::Tex(*pkh)
                    .to_zcash_address(&network)
                    .to_string(),
            ),
            _ => None,
        })
        .unwrap_or_default();

    let unified = unified_addr.encode(&network);
    let sapling = unified_addr
        .sapling()
        .map(|s| s.encode(&network))
        .unwrap_or_default();
    let orchard = unified_addr
        .orchard()
        .map(|o| {
            UnifiedAddress::from_receivers(Some(*o), None, None, None, None)
                .ok_or_else(|| ZecError::GenericError("failed to construct Orchard-only UA".into()))
                .map(|ua| ZcashAddress::Unified(Box::new(ua)).encode(&network))
        })
        .transpose()? // Result<Option<String>, ZecError>
        .unwrap_or_default();

    // --- Derive the Specific Transparent Keys at the Correct Index ---
    let transparent_index = NonHardenedChildIndex::try_from(diversifier_index)
        .map_err(|_| ZecError::GenericError("Could not convert diversifier index".to_string()))?;
    let account_priv_key = usk
        .transparent()
        .ok_or_else(|| ZecError::GenericError("spending key has no transparent component".into()))?;
    let external_sk = account_priv_key
        .derive_external_secret_key(transparent_index)
        .map_err(|e| {
            ZecError::GenericError(format!("Failed to derive external secret key: {e}"))
        })?;
    let pubkey = external_sk.public_key();

    // --- Return the Final Struct ---
    Ok(ZecAccount {
        private_key: external_sk.to_secret_bytes().to_vec(),
        public_key: pubkey.serialize().to_vec(),
        index: transparent_index.index(),
        transparent,
        tex,
        sapling,
        orchard,
        unified,
    })
}

pub fn derive_uivk_from_ufvk(ufvk: String, network: Network) -> Result<String, ZecError> {
    let ufvk = UnifiedFullViewingKey::decode(&network, &ufvk)
        .map_err(|e| ZecError::GenericError(format!("Failed to decode UFVK: {e}")))?;

    let encoded = ufvk
        .to_unified_incoming_viewing_key()
        .encode(&network)
        .map_err(|e| ZecError::GenericError(format!("Failed to encode derived UIVK: {e}")))?;

    let (_, revision, parsed) = unified::Uivk::decode(&encoded)
        .map_err(|e| ZecError::GenericError(format!("Failed to parse derived UIVK: {e}")))?;

    // Retain only shielded receivers (Sapling & Orchard) when exporting the UIVK.
    let items = parsed
        .items_as_parsed()
        .iter()
        .filter(|item| {
            matches!(
                item,
                unified::Uitem::Data(unified::Ivk::Sapling(_) | unified::Ivk::Orchard(_))
            )
        })
        .cloned()
        .collect::<Vec<_>>();

    let filtered = unified::Uivk::try_from_items(revision, items)
        .map_err(|e| ZecError::GenericError(format!("Failed to encode filtered UIVK: {e}")))?;

    Ok(filtered.encode(&network.network_type()))
}

pub fn derive_ivks_from_uivk(uivk: String, network: Network) -> Result<ShieldedIvks, ZecError> {
    let parsed = UnifiedIncomingViewingKey::decode(&network, &uivk)
        .map_err(|e| ZecError::GenericError(format!("Failed to decode UIVK: {e}")))?;

    let sapling_bytes = parsed
        .sapling()
        .as_ref()
        .ok_or_else(|| {
            ZecError::GenericError(
                "UIVK missing Sapling component required for memo decryption".into(),
            )
        })?
        .to_bytes();
    let orchard_bytes = parsed
        .orchard()
        .as_ref()
        .ok_or_else(|| {
            ZecError::GenericError(
                "UIVK missing Orchard component required for memo decryption".into(),
            )
        })?
        .to_bytes();

    Ok(ShieldedIvks {
        // Encode the entire Sapling IVK (diversifier key || scalar) so decryptors have all context.
        sapling_ivk: hex::encode(sapling_bytes),
        orchard_ivk: hex::encode(orchard_bytes),
    })
}

pub fn derive_inbound_shielded_info(
    mnemonic: String,
    network: Network,
) -> Result<InboundShieldedInfo, ZecError> {
    let mnemonic_phrase = mnemonic.clone();
    let mnemonic = Mnemonic::<English>::from_phrase(&mnemonic_phrase)
        .map_err(|e| ZecError::GenericError(e.to_string()))?;
    let seed = mnemonic.to_seed("").to_vec();
    let usk = UnifiedSpendingKey::from_seed(&network, &seed, AccountId::ZERO)
        .map_err(|e| ZecError::GenericError(e.to_string()))?;
    let ufvk = usk.to_unified_full_viewing_key();
    let request = UnifiedAddressRequest::unsafe_custom(Require, Require, Omit);
    let (ua, _) = ufvk
        .default_address(request)
        .map_err(|e| ZecError::GenericError(e.to_string()))?;

    let sapling_receiver = ua
        .sapling()
        .ok_or_else(|| ZecError::GenericError("UA missing Sapling receiver".into()))?;
    let sapling_addr = ZcashAddress::Sapling(Box::new(*sapling_receiver)).encode(&network);

    let orchard_receiver = ua
        .orchard()
        .ok_or_else(|| ZecError::GenericError("UA missing Orchard receiver".into()))?;
    let orchard_only = UnifiedAddress::from_receivers(Some(*orchard_receiver), None, None, None, None)
        .ok_or_else(|| ZecError::GenericError("failed to build Orchard-only UA".into()))?
        .encode(&network);

    let uivk = ufvk.to_unified_incoming_viewing_key();
    let uivk_encoded = uivk
        .encode(&network)
        .map_err(|e| ZecError::GenericError(format!("Failed to encode UIVK: {e}")))?;
    let ShieldedIvks {
        sapling_ivk,
        orchard_ivk,
    } = derive_ivks_from_uivk(uivk_encoded.clone(), network)?;

    Ok(InboundShieldedInfo {
        ua: ua.encode(&network),
        sapling_receiver: sapling_addr,
        orchard_receiver: orchard_only,
        uivk: uivk_encoded,
        sapling_ivk,
        orchard_ivk,
    })
}

pub fn uivk_matches_unified_address(
    uivk: String,
    ua: String,
    network: Network,
) -> Result<bool, ZecError> {
    let parsed_uivk = UnifiedIncomingViewingKey::decode(&network, &uivk)
        .map_err(|e| ZecError::GenericError(format!("failed to decode UIVK: {e}")))?;

    let ua = UnifiedAddress::decode(&network, &ua)
        .map_err(|_| ZecError::GenericError("failed to decode unified address".into()))?;

    if let Some(sapling_addr) = ua.sapling() {
        let Some(uivk_sapling) = parsed_uivk.sapling().as_ref() else {
            return Ok(false);
        };

        let diversifier = sapling_addr.diversifier();
        let Some(derived) = uivk_sapling.address(*diversifier) else {
            return Ok(false);
        };

        if &derived != sapling_addr {
            return Ok(false);
        }
    }

    if let Some(orchard_addr) = ua.orchard() {
        let Some(uivk_orchard) = parsed_uivk.orchard().as_ref() else {
            return Ok(false);
        };

        let diversifier = orchard_addr.diversifier();
        if uivk_orchard.address(diversifier) != *orchard_addr {
            return Ok(false);
        }
    }

    Ok(true)
}

/*
// This new function handles the mnemonic-to-seed conversion.
pub fn generate_seed_from_mnemonic(mnemonic: String) -> Result<Vec<u8>, ZecError> {
    // Parse the mnemonic phrase, assuming English word list.
    let mnemonic = Mnemonic::<English>::from_phrase(&mnemonic)
        .map_err(|e| ZecError::GenericError(e.to_string()))?;

    // Create the seed with an empty passphrase, which is the standard.
    let seed_array = mnemonic.to_seed("");

    // The .to_seed() method returns a [u8; 64] array. Convert it to a Vec<u8>.
    Ok(seed_array.to_vec())
}

pub fn derive_addresses_from_mnemonic(mnemonic: String, network: Network) -> Result<ZecAddresses, ZecError> {
    let seed = generate_seed_from_mnemonic(mnemonic)?;
    derive_addresses_from_seed(seed, network)
}

pub fn derive_transparent_keys_from_mnemonic(mnemonic: String, network: Network) -> Result<ZecTransparentKeys, ZecError> {
    let seed = generate_seed_from_mnemonic(mnemonic)?;
    derive_transparent_keys_from_seed(seed, network)
}

pub fn derive_addresses_from_seed(seed: Vec<u8>, network: Network) -> Result<ZecAddresses, ZecError> {
    if seed.len() < 64 {
        return Err(ZecError::GenericError(
            "Seed must be at least 64 bytes".to_string(),
        ));
    }


    // Derive the master keys and the complete Unified Address.
    let usk = UnifiedSpendingKey::from_seed(
        &network,
        &seed,
        //AccountId::try_from(0).unwrap(),
        AccountId::ZERO,
    ).map_err(|e| ZecError::GenericError(format!("Failed to derive USK: {}", e)))?;

    let uivk = usk.to_unified_full_viewing_key().to_unified_incoming_viewing_key();

    // Create a request for a "rich" UA that contains all possible components.
    let request = UnifiedAddressRequest::unsafe_custom(
        Require, // Orchard
        Require, // Sapling
        Require, // Transparent (P2PKH)
    );

    // Generate the complete UnifiedAddress object. This is our source of truth.
    let (unified_addr, _) = uivk.default_address(request)
        .map_err(|e| ZecError::GenericError(format!("Failed to generate default address: {}", e)))?;

    // Extract the parts from the complete UA
    let mut t_addr = String::new();
    let mut s_addr = String::new();
    let mut o_addr = String::new();

    // Extract the transparent component, if it exists, and encode it.
    if let Some(transparent_receiver) = unified_addr.transparent().and_then(TransparentReceiver::legacy) {
        t_addr = transparent_receiver.encode(&network);
    }

    // Extract the Sapling component, if it exists, and encode it.
    if let Some(sapling_receiver) = unified_addr.sapling() {
        s_addr = sapling_receiver.encode(&network);
    }

    // Extract the Orchard component, if it exists, and encode it.
    if let Some(orchard_receiver) = unified_addr.orchard() {
        // An individual Orchard receiver is encoded as a UA containing only that receiver.
        let orchard_ua = UnifiedAddress::from_receivers(Some(*orchard_receiver), None, None, None, None)
            .ok_or_else(|| ZecError::GenericError("Failed to construct Orchard-only UA for encoding".to_string()))?;
        let orchard_zcash_address = ZcashAddress::Unified(orchard_ua);
        o_addr = orchard_zcash_address.encode(&network);
    }

    Ok(ZecAddresses {
        unified: unified_addr.encode(&network),
        transparent: t_addr,
        sapling: s_addr,
        orchard: o_addr,
    })
}

pub fn derive_transparent_keys_from_seed(
    seed: Vec<u8>,
    network: Network,
) -> Result<ZecTransparentKeys, ZecError> {
    if seed.len() < 64 {
        return Err(ZecError::GenericError(
            "Seed must be at least 64 bytes".to_string(),
        ));
    }

    // Derive the UnifiedSpendingKey. This is the single source of truth.
    let usk = UnifiedSpendingKey::from_seed(&network, &seed, AccountId::ZERO)
        .map_err(|e| ZecError::GenericError(format!("Failed to derive USK: {}", e)))?;

    // Get the Unified Incoming Viewing Key to perform the cross-pool search.
    let uivk = usk.to_unified_full_viewing_key().to_unified_incoming_viewing_key();
    let request = UnifiedAddressRequest::unsafe_custom(
        Require,
        Require,
        Require,
    );

    // Find the default Unified Address AND the diversifier index that was used.
    // This finds the correct index 'N'.
    let (unified_addr, diversifier_index) = uivk.default_address(request)
        .map_err(|e| ZecError::GenericError(format!("Failed to find default UA: {}", e)))?;

    // Convert the found diversifier index into a transparent-specific child index.
    let transparent_index = NonHardenedChildIndex::try_from(diversifier_index)
        .map_err(|_| ZecError::GenericError("Could not convert diversifier index".to_string()))?;

    // Get the transparent account private key from the USK.
    let account_priv_key = usk
        .transparent()
        .ok_or_else(|| ZecError::GenericError("spending key has no transparent component".into()))?;

    // Derive the secret key for the address at the index 'N'.
    let external_sk = account_priv_key
        .derive_external_secret_key(transparent_index)
        .map_err(|e| ZecError::GenericError(format!("Failed to derive external secret key: {}", e)))?;

    // Derive the public key from the secret key.
    let secp = Secp256k1::signing_only();
    let pubkey = external_sk.public_key();

    // Extract the address string from the unified address bundle we already found.
    let transparent_addr_str = unified_addr
        .transparent()
        .and_then(TransparentReceiver::legacy)
        .map(|t| t.encode(&network))
        .unwrap_or_default();

    // Build and return the final struct. All data is now consistent.
    Ok(ZecTransparentKeys {
        private_key: external_sk.to_secret_bytes().to_vec(),
        public_key: pubkey.serialize().to_vec(),
        address: transparent_addr_str,
        index: transparent_index.index(),
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::network::Network;
    use bip32::{ChildNumber, ExtendedPrivateKey, PrivateKey};
    use zip32::AccountId;
    use hex;
    use zcash_protocol::consensus::NetworkConstants;
    use secp256k1::SecretKey;

    #[test]
    fn debug_derivation_discrepancy() {
        // The exact same 64-byte seed from your Go test logs.
        let seed_hex = "7acd51896a26b7acee2c9af0f68dd3e92fe0f396282229da18af300485ae34412374ed645cffe143763152e66ec7866a11b71aff9e89115196f57d9d311aa6bf";
        let seed = hex::decode(seed_hex).expect("Failed to decode seed hex");
        let network = Network::Regtest;


        // --- METHOD 1: The "Official" zcash_keys UnifiedSpendingKey Derivation ---
        let zcash_keys_result = derive_transparent_keys_from_seed(seed.clone(), network)
            .expect("zcash_keys derivation failed");


        // --- METHOD 2: "Standard" BIP44 Manual Derivation
        // This mimics what the standard Go libraries are doing.
        // Path: m/44'/133'/0'/0/<index> - mainnet transparent
        // Path: m/44'/1'/0'/0/<index> - regtest/testnet

        let master_xprv = ExtendedPrivateKey::<SecretKey>::new(seed.clone())
            .expect("Failed to create master key from seed");

        let account_xprv = master_xprv
            .derive_child(ChildNumber::new(44, true).unwrap())
            .and_then(|k| k.derive_child(ChildNumber::new(network.coin_type(), true).unwrap())) // 1 (regtest) 133 (mainnet)'
            .and_then(|k| k.derive_child(ChildNumber::new(u32::from(AccountId::AccountId::ZERO), true).unwrap())) // 0'
            .expect("Failed to derive account path");

        let change_xprv = account_xprv.derive_child(ChildNumber::new(0, false).unwrap()) // 0
            .expect("Failed to derive change path");

        // Use the index found by the official method to ensure we are comparing the same leaf node.
        let address_xprv = change_xprv.derive_child(ChildNumber::new(zcash_keys_result.index, false).unwrap())
            .expect("Failed to derive address path");

        let standard_priv_key = address_xprv.private_key();
        let secp = Secp256k1::new();
        let standard_pub_key = standard_priv_key.public_key(&secp);


        // --- ASSERTION ---
        // This assertion will almost certainly fail, and that will be our proof.
        assert_eq!(
            zcash_keys_result.private_key,
            standard_priv_key.to_bytes().to_vec(),
            "The private keys derived by the two methods DO NOT MATCH!"
        );
    }
}
*/
