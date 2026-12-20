//! Address decoding as shipped in the v1.135.0 library.
//!
//! The NU7-capable crates parse unified addresses differently from the
//! librustzcash revision v1.135.0 was built with (for example a Revision 0 UA
//! carrying a ZIP 316 MUST-understand metadata item, typecodes 0xE0..=0xFC, is
//! rejected by the new decoder but accepted by the old one). While the network
//! version stays below 1.136.0, old and new binaries run the same rules side by
//! side, so every rule gated below 1.136.0 decodes here, with the old
//! `zcash_address`, `sapling-crypto` and `orchard` crates. The receiver
//! conversion mirrors `zcash_keys::address::Address::decode` at that revision.
use crate::error::ZecError;
use crate::network::Network;
use zcash_address_v135::unified::{self, Container, Encoding};
use zcash_address_v135::{ConversionError, ToAddress, TryFromAddress, ZcashAddress};
use zcash_protocol_v135::consensus::NetworkType;

/// A decoded address, reduced to what the pre-1.136 rules read.
pub(crate) enum Decoded {
    Tex([u8; 20]),
    P2pkh([u8; 20]),
    P2sh([u8; 20]),
    Sapling(sapling_v135::PaymentAddress),
    Unified(Unified),
}

pub(crate) struct Unified {
    pub orchard: Option<orchard_v135::Address>,
    pub sapling: Option<sapling_v135::PaymentAddress>,
    pub transparent: Option<Transparent>,
}

#[derive(Clone, Copy)]
pub(crate) enum Transparent {
    P2pkh([u8; 20]),
    P2sh([u8; 20]),
}

impl Unified {
    pub fn has_transparent(&self) -> bool {
        self.transparent.is_some()
    }
    pub fn has_sapling(&self) -> bool {
        self.sapling.is_some()
    }
    pub fn has_orchard(&self) -> bool {
        self.orchard.is_some()
    }
}

fn network_type(network: &Network) -> NetworkType {
    match network {
        Network::Main => NetworkType::Main,
        Network::Test => NetworkType::Test,
        Network::Regtest => NetworkType::Regtest,
    }
}

impl TryFromAddress for Decoded {
    type Error = &'static str;

    fn try_from_sapling(
        _net: NetworkType,
        data: [u8; 43],
    ) -> Result<Self, ConversionError<Self::Error>> {
        let pa = sapling_v135::PaymentAddress::from_bytes(&data)
            .ok_or("Invalid Sapling payment address")?;
        Ok(Decoded::Sapling(pa))
    }

    fn try_from_unified(
        _net: NetworkType,
        ua: unified::Address,
    ) -> Result<Self, ConversionError<Self::Error>> {
        let mut orchard = None;
        let mut sapling = None;
        let mut transparent = None;
        for item in ua.items_as_parsed() {
            match item {
                unified::Receiver::Orchard(data) => {
                    orchard = Some(
                        Option::from(orchard_v135::Address::from_raw_address_bytes(data))
                            .ok_or(ConversionError::User("Invalid Orchard receiver in Unified Address"))?,
                    );
                }
                unified::Receiver::Sapling(data) => {
                    sapling = Some(
                        sapling_v135::PaymentAddress::from_bytes(data)
                            .ok_or(ConversionError::User("Invalid Sapling receiver in Unified Address"))?,
                    );
                }
                unified::Receiver::P2pkh(data) => transparent = Some(Transparent::P2pkh(*data)),
                unified::Receiver::P2sh(data) => transparent = Some(Transparent::P2sh(*data)),
                unified::Receiver::Unknown { .. } => {}
            }
        }
        Ok(Decoded::Unified(Unified { orchard, sapling, transparent }))
    }

    fn try_from_transparent_p2pkh(
        _net: NetworkType,
        data: [u8; 20],
    ) -> Result<Self, ConversionError<Self::Error>> {
        Ok(Decoded::P2pkh(data))
    }

    fn try_from_transparent_p2sh(
        _net: NetworkType,
        data: [u8; 20],
    ) -> Result<Self, ConversionError<Self::Error>> {
        Ok(Decoded::P2sh(data))
    }

    fn try_from_tex(
        _net: NetworkType,
        data: [u8; 20],
    ) -> Result<Self, ConversionError<Self::Error>> {
        Ok(Decoded::Tex(data))
    }
}

/// `zcash_keys::address::Address::decode` at the v1.135.0 revision.
pub(crate) fn decode(network: &Network, address: &str) -> Option<Decoded> {
    address
        .parse::<ZcashAddress>()
        .ok()?
        .convert_if_network(network_type(network))
        .ok()
}

fn encode_transparent(t: Transparent, net: NetworkType) -> String {
    match t {
        Transparent::P2pkh(d) => ZcashAddress::from_transparent_p2pkh(net, d).to_string(),
        Transparent::P2sh(d) => ZcashAddress::from_transparent_p2sh(net, d).to_string(),
    }
}

fn encode_sapling(pa: &sapling_v135::PaymentAddress, net: NetworkType) -> String {
    ZcashAddress::from_sapling(net, pa.to_bytes()).to_string()
}

fn encode_orchard_only(o: &orchard_v135::Address, net: NetworkType) -> Result<String, ZecError> {
    let ua = unified::Address::try_from_items(vec![unified::Receiver::Orchard(
        o.to_raw_address_bytes(),
    )])
    .map_err(|_| ZecError::GenericError("failed to construct Orchard-only UA".into()))?;
    Ok(ZcashAddress::from_unified(net, ua).to_string())
}

/// Canonical receiver strings of a unified address, as the v1.135.0
/// `derive_unified_address_components` produced them.
pub(crate) struct Components {
    pub transparent: Option<String>,
    pub sapling: Option<String>,
    pub orchard: Option<String>,
}

pub(crate) fn components(ua: &Unified, network: &Network) -> Result<Components, ZecError> {
    let net = network_type(network);
    Ok(Components {
        transparent: ua.transparent.map(|t| encode_transparent(t, net)),
        sapling: ua.sapling.as_ref().map(|s| encode_sapling(s, net)),
        orchard: ua.orchard.as_ref().map(|o| encode_orchard_only(o, net)).transpose()?,
    })
}

/// Canonical string of a non-unified address (TEX maps to its P2PKH receiver).
pub(crate) fn encode_single(addr: &Decoded, network: &Network) -> Option<String> {
    let net = network_type(network);
    match addr {
        Decoded::Tex(d) | Decoded::P2pkh(d) => Some(encode_transparent(Transparent::P2pkh(*d), net)),
        Decoded::P2sh(d) => Some(encode_transparent(Transparent::P2sh(*d), net)),
        Decoded::Sapling(pa) => Some(encode_sapling(pa, net)),
        Decoded::Unified(_) => None,
    }
}
