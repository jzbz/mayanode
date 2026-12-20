use std::fmt;
use zcash_protocol::{
    consensus::{BlockHeight, MainNetwork, NetworkType, NetworkUpgrade, Parameters, TestNetwork},
    local_consensus::LocalNetwork,
};

// Defines a custom Network enum encompassing Main, Test, and Regtest variants,
// primarily designed to implement the `Parameters` trait needed by some Zcash functions,
// mapping Regtest to a specific set of local consensus rules.

#[derive(Copy, Clone, Debug)]
pub enum Network {
    Main,
    Test,
    Regtest,
}

impl Parameters for Network {
    fn network_type(&self) -> NetworkType {
        match self {
            Network::Main => MainNetwork.network_type(),
            Network::Test => TestNetwork.network_type(),
            Network::Regtest => REGTEST.network_type(),
        }
    }

    fn activation_height(
        &self,
        nu: NetworkUpgrade,
    ) -> Option<zcash_protocol::consensus::BlockHeight> {
        match self {
            Network::Main => MainNetwork.activation_height(nu),
            Network::Test => TestNetwork.activation_height(nu),
            Network::Regtest => {
                #[cfg(feature = "e2e")]
                if let Some(h) = e2e_regtest_nu6_3_override(nu) {
                    return Some(h);
                }
                REGTEST.activation_height(nu)
            }
        }
    }
}

/// E2E-only override for the regtest NU6.3 activation height, via the
/// `ZEC_REGTEST_NU6_3_HEIGHT` env var. The Ironwood boundary e2e needs NU6.3
/// to activate late (e.g. 150) so an Orchard note can be funded BEFORE
/// activation (ZIP 2006 forbids new Orchard outputs afterwards) and spent
/// after it; zebrad is started with the matching schedule (NU6_3_HEIGHT in
/// js/regtest-setup.sh). Compiled only with the `e2e` feature — the shipped
/// uniffi/shielded libraries never read the environment.
#[cfg(feature = "e2e")]
fn e2e_regtest_nu6_3_override(nu: NetworkUpgrade) -> Option<BlockHeight> {
    if !matches!(nu, NetworkUpgrade::Nu6_3) {
        return None;
    }
    let raw = std::env::var("ZEC_REGTEST_NU6_3_HEIGHT").ok()?;
    raw.parse::<u32>().ok().map(BlockHeight::from_u32)
}

impl fmt::Display for Network {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        let s = match self {
            Network::Main => "Mainnet",
            Network::Test => "Testnet",
            Network::Regtest => "Regtest",
        };
        write!(f, "{s}")
    }
}

pub const REGTEST: LocalNetwork = LocalNetwork {
    // network_type_override: Some(NetworkType::Regtest), // Explicitly set the type
    overwinter: Some(BlockHeight::from_u32(1)),
    sapling: Some(BlockHeight::from_u32(1)),
    blossom: Some(BlockHeight::from_u32(1)),
    heartwood: Some(BlockHeight::from_u32(1)),
    canopy: Some(BlockHeight::from_u32(1)),
    // Regtest should match zebrad activation heights (NU5/NU6/NU6.1/NU6.2/NU6.3 enabled via config).
    nu5: Some(BlockHeight::from_u32(2)),
    nu6: Some(BlockHeight::from_u32(3)),
    nu6_1: Some(BlockHeight::from_u32(4)),
    nu6_2: Some(BlockHeight::from_u32(5)),
    nu6_3: Some(BlockHeight::from_u32(6)),
    // NU7 is off in regtest unless an e2e opts in (see the NU7 override).
    nu7: None,
    // NU8 is off in regtest too; zebrad regtest enables it only by config.
    nu8: None,
};
