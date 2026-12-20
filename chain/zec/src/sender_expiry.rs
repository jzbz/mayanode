use crate::error::ZecError;
use zcash_primitives::transaction::builder::Builder;
use zcash_protocol::consensus::{BlockHeight, Parameters};

// Expiry is a block height, not a timestamp (Zcash consensus upper bound).
const MAX_EXPIRY_HEIGHT: u32 = 500_000_000;

pub(crate) fn with_shielded_expiry<P: Parameters, U>(
    builder: Builder<P, U>,
    expiry_height: Option<u32>,
) -> Result<Builder<P, U>, ZecError> {
    match expiry_height {
        None => Ok(builder),
        Some(expiry)
            if expiry > u32::from(builder.target_height()) && expiry < MAX_EXPIRY_HEIGHT =>
        {
            Ok(builder.with_expiry_height(BlockHeight::from_u32(expiry)))
        }
        Some(expiry) => Err(ZecError::GenericError(format!(
            "expiry height {expiry} must exceed target height {} and be below {MAX_EXPIRY_HEIGHT}",
            builder.target_height()
        ))),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use zcash_primitives::transaction::builder::BuildConfig;
    use zcash_protocol::consensus::{BranchId, NetworkUpgrade, TEST_NETWORK};

    fn builder(height: u32) -> Builder<zcash_protocol::consensus::TestNetwork, ()> {
        Builder::new(
            TEST_NETWORK,
            BlockHeight::from_u32(height),
            BuildConfig::Standard {
                sapling_anchor: None,
                orchard_anchor: None,
                ironwood_anchor: None,
                orchard_padding: zcash_primitives::transaction::builder::BundlePadding::DEFAULT,
                ironwood_padding: zcash_primitives::transaction::builder::BundlePadding::DEFAULT,
            },
        )
    }

    #[test]
    fn expiry_does_not_advance_consensus_target() {
        // A lifetime crossing the next upgrade must not select its branch
        // before the target block actually activates it.
        let activation = TEST_NETWORK
            .activation_height(NetworkUpgrade::Nu6_3)
            .unwrap();
        let height = u32::from(activation) - 1;
        let before = BranchId::for_height(&TEST_NETWORK, BlockHeight::from_u32(height));
        assert_ne!(before, BranchId::for_height(&TEST_NETWORK, activation));
        let updated = with_shielded_expiry(builder(height), Some(height + 1800)).unwrap();
        assert_eq!(updated.target_height(), BlockHeight::from_u32(height));
        assert_eq!(
            BranchId::for_height(updated.params(), updated.target_height()),
            before
        );
        assert_eq!(
            with_shielded_expiry(builder(height), None)
                .unwrap()
                .target_height(),
            updated.target_height()
        );
    }

    #[test]
    fn rejects_disabled_past_and_timestamp_expiries() {
        for expiry in [0, 99, 100, MAX_EXPIRY_HEIGHT, u32::MAX] {
            assert!(with_shielded_expiry(builder(100), Some(expiry)).is_err());
        }
        assert!(with_shielded_expiry(builder(100), Some(101)).is_ok());
    }
}
