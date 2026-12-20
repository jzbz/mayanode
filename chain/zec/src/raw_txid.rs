use crate::error::ZecError;
use std::io::Cursor;
use zcash_primitives::transaction::Transaction;
use zcash_protocol::consensus::BranchId;

/// Canonical ZIP-244 transaction ID in RPC/display byte order, from the exact
/// signed v5/v6 payload. Zebra does not implement decoderawtransaction. Both formats carry
/// the consensus branch in the header, so no mutable chain-tip lookup is needed.
/// This parses bytes; acceptance still requires the node's broadcast or lookup.
pub fn txid_from_raw(tx_bytes: Vec<u8>) -> Result<String, ZecError> {
    if tx_bytes.len() < 12
        || (![0x80000005u32.to_le_bytes(), 0x80000006u32.to_le_bytes()]
            .contains(&tx_bytes[..4].try_into().unwrap()))
    {
        return Err(ZecError::GenericError(
            "expected a complete v5/v6 transaction header".into(),
        ));
    }
    let branch = u32::from_le_bytes(tx_bytes[8..12].try_into().unwrap());
    let branch = BranchId::try_from(branch)
        .map_err(|e| ZecError::GenericError(format!("invalid transaction branch: {e}")))?;
    let mut cursor = Cursor::new(tx_bytes.as_slice());
    let tx = Transaction::read(&mut cursor, branch)
        .map_err(|e| ZecError::GenericError(format!("invalid transaction: {e}")))?;
    if cursor.position() != tx_bytes.len() as u64 {
        return Err(ZecError::GenericError(
            "trailing bytes after transaction".into(),
        ));
    }
    Ok(tx.txid().to_string())
}

#[cfg(test)]
mod tests {
    use super::*;
    // Existing ZEC RPC/signing fixture, independently shared by Go tests.
    const RAW: &str = "050000800a27a7265510e7c800000000d300000001d9cff0f746eae15e3f59eb448f1e0d95785ce7f213a26922ba5168407970a3ea000000006b483045022100b32d055ad1926f452e1ceeb012491653ed2d55f872d2a8d378cb7ff27cb91bde022047af55d2907559c0b18ea86c973029ef4dbe5d22a8eb35e5ecac1fbf8d8108cd01210390fe79d1719ab60369c9e710739aefb9d7db411733aa711b467b60232f47d81fffffffff0264000000000000001976a91493ce48570b55c42c2af816aeaba06cfee1224fae88ac1cf06759000000001976a91422db56f1d0f603ca56d85c2cb7b65d18c2802d1488ac000000";

    #[test]
    fn canonical_v6_identity_and_strict_parse() {
        use zcash_primitives::transaction::{Authorized, TransactionData};
        use zcash_protocol::consensus::BlockHeight;
        let tx = TransactionData::<Authorized>::from_parts_v6(
            BranchId::Nu6_3,
            0,
            BlockHeight::from_u32(100),
            None,
            None,
            None,
            None,
        )
        .freeze()
        .unwrap();
        let mut raw = Vec::new();
        tx.write(&mut raw).unwrap();
        assert_eq!(txid_from_raw(raw.clone()).unwrap(), tx.txid().to_string());
        raw.push(0);
        assert!(txid_from_raw(raw).is_err());
    }

    #[test]
    fn canonical_v5_identity_and_strict_parse() {
        let raw = hex::decode(RAW).unwrap();
        let txid = txid_from_raw(raw.clone()).unwrap();
        assert_eq!(txid.len(), 64);
        assert_eq!(
            txid,
            "191043c61519ea43295a085c8c7e8b47e8ce7b40bca6975c8e552e24652dcb6b"
        );
        for length in [0, 4, 11, raw.len() - 1] {
            assert!(txid_from_raw(raw[..length].to_vec()).is_err());
        }
        let mut trailing = raw.clone();
        trailing.push(0);
        assert!(txid_from_raw(trailing).is_err());
        let mut bad_branch = raw.clone();
        bad_branch[8..12].copy_from_slice(&0xffffffffu32.to_le_bytes());
        assert!(txid_from_raw(bad_branch).is_err());
        let mut unsupported = raw;
        unsupported[0] = 4;
        assert!(txid_from_raw(unsupported).is_err());
    }
}
