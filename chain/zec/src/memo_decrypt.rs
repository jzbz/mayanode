use crate::error::ZecError;
use crate::network::Network;

use orchard::keys::{
    IncomingViewingKey as OrchardIncomingViewingKey, OutgoingViewingKey as OrchardOutgoingViewingKey,
};
use sapling::{
    keys::OutgoingViewingKey as SaplingOutgoingViewingKey,
    note_encryption::{try_sapling_note_decryption, try_sapling_output_recovery, Zip212Enforcement},
    zip32::IncomingViewingKey,
};
use serde::{Deserialize, Serialize};
use std::io::Cursor;
use zcash_keys::address::Receiver as UnifiedReceiver;
use zcash_keys::encoding::AddressCodec;
use zcash_primitives::transaction::Transaction;
use zcash_protocol::{
    consensus::{BlockHeight, BranchId as ZcashBranchId, Parameters},
    memo::{Memo, MemoBytes},
};

#[derive(Clone, Copy, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub enum ShieldedPool {
    Sapling,
    Orchard,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct DecryptedShieldedOutput {
    pub pool: ShieldedPool,
    pub address: String,
    pub amount: u64,
    pub memo: String,
}

/// Attempts to decrypt a Sapling shielded output and extract the memo.
///
/// # Arguments
/// * `output_bytes` - The raw bytes of a Sapling OutputDescription
/// * `ivk_bytes` - The Incoming Viewing Key bytes (32 bytes)
/// * `tx_bytes` - Full transaction bytes (needed for branch ID)
/// * `mined_height` - Block height where transaction was mined
/// * `network` - Network (Mainnet/Testnet)
///
/// # Returns
/// * `Ok(Some(Vec<u8>))` - Successfully decrypted memo bytes (up to 512 bytes)
/// * `Ok(None)` - Output could not be decrypted with this IVK (not ours)
/// * `Err` - Parsing or decryption error
pub fn try_decrypt_sapling_memo(
    tx_bytes: Vec<u8>,
    ivk_bytes: Vec<u8>,
    mined_height: u32,
    network: Network,
) -> Result<Option<Vec<u8>>, ZecError> {
    // Parse IVK from bytes - Sapling IVK is 64 bytes (diversifier key || scalar)
    if ivk_bytes.len() != 64 {
        return Err(ZecError::GenericError(format!(
            "Invalid Sapling IVK length: expected 64 bytes, got {}",
            ivk_bytes.len()
        )));
    }

    let mut ivk_arr = [0u8; 64];
    ivk_arr.copy_from_slice(&ivk_bytes);

    let ivk = IncomingViewingKey::from_bytes(&ivk_arr)
        .into_option()
        .ok_or_else(|| ZecError::GenericError("Invalid IVK bytes".into()))?;
    let pivk = ivk.prepare();

    // Determine branch ID from height
    let height = BlockHeight::from_u32(mined_height);
    let branch_id = ZcashBranchId::for_height(&network, height);

    // Parse transaction
    let mut cur = Cursor::new(&tx_bytes[..]);
    let tx = Transaction::read(&mut cur, branch_id)
        .map_err(|e| ZecError::GenericError(format!("Failed to parse transaction: {e}")))?;

    // Get Sapling bundle
    let sapling_bundle = match tx.sapling_bundle() {
        Some(bundle) => bundle,
        None => return Ok(None), // No Sapling outputs in this tx
    };

    let zip212 = Zip212Enforcement::On;

    // Try to decrypt each output
    for output in sapling_bundle.shielded_outputs() {
        if let Some((_note, _addr, memo)) = try_sapling_note_decryption(&pivk, output, zip212) {
            // Successfully decrypted - extract memo
            // Memo is a [u8; 512] array, convert to Vec<u8>
            let memo_slice: &[u8] = memo.as_ref();
            return Ok(Some(memo_slice.to_vec()));
        }
    }

    // None of the outputs could be decrypted with this IVK
    Ok(None)
}

/// Attempts to decrypt an Orchard shielded action and extract the memo.
///
/// # Arguments
/// * `tx_bytes` - Full transaction bytes
/// * `ivk_bytes` - The Orchard Incoming Viewing Key bytes
/// * `mined_height` - Block height where transaction was mined
/// * `network` - Network (Mainnet/Testnet)
///
/// # Returns
/// * `Ok(Some(Vec<u8>))` - Successfully decrypted memo bytes (up to 512 bytes)
/// * `Ok(None)` - Output could not be decrypted with this IVK (not ours)
/// * `Err` - Parsing or decryption error
pub fn try_decrypt_orchard_memo(
    tx_bytes: Vec<u8>,
    ivk_bytes: Vec<u8>,
    mined_height: u32,
    network: Network,
) -> Result<Option<Vec<u8>>, ZecError> {
    if ivk_bytes.len() != 64 {
        return Err(ZecError::GenericError(format!(
            "Invalid Orchard IVK length: expected 64 bytes, got {}",
            ivk_bytes.len()
        )));
    }

    let mut ivk_arr = [0u8; 64];
    ivk_arr.copy_from_slice(&ivk_bytes);

    let ivk = OrchardIncomingViewingKey::from_bytes(&ivk_arr)
        .into_option()
        .ok_or_else(|| ZecError::GenericError("Invalid Orchard IVK bytes".into()))?;

    let height = BlockHeight::from_u32(mined_height);
    let branch_id = ZcashBranchId::for_height(&network, height);

    let mut cur = Cursor::new(&tx_bytes[..]);
    let tx = Transaction::read(&mut cur, branch_id)
        .map_err(|e| ZecError::GenericError(format!("Failed to parse transaction: {e}")))?;

    // Probe both pools. From NU6.3 the Orchard pool is spend-only and new notes land in
    // Ironwood. ZIP 229: Orchard IVK material authorizes both pools; the bundles only
    // differ by note plaintext version (V2 Orchard / V3 Ironwood). Bundle::decrypt_*
    // selects OrchardDomain vs IronwoodDomain from BundleVersion — using OrchardDomain
    // for Ironwood actions silently fails (lead byte 0x03 rejected).
    for bundle in [tx.orchard_bundle(), tx.ironwood_bundle()]
        .into_iter()
        .flatten()
    {
        if let Some((_, _, _, _, memo)) = bundle
            .decrypt_outputs_with_keys(std::slice::from_ref(&ivk))
            .into_iter()
            .next()
        {
            return Ok(Some(memo.to_vec()));
        }
    }

    Ok(None)
}

/// Attempts to decrypt every Sapling/Orchard output in `tx_bytes` using zero OVK.
///
/// Returns all successfully recovered notes, including their pool, amount, address, and memo text.
pub fn decrypt_shielded_outputs(
    tx_bytes: Vec<u8>,
    network: Network,
    mined_height: u32,
) -> Result<Vec<DecryptedShieldedOutput>, ZecError> {
    let height = BlockHeight::from_u32(mined_height);
    let branch_id = ZcashBranchId::for_height(&network, height);

    let mut cursor = Cursor::new(&tx_bytes[..]);
    let tx = Transaction::read(&mut cursor, branch_id)
        .map_err(|e| ZecError::GenericError(format!("Failed to parse transaction: {e}")))?;

    let zero_ovk = [0u8; 32];
    let sapling_ovk = SaplingOutgoingViewingKey(zero_ovk);
    let orchard_ovk = OrchardOutgoingViewingKey::from(zero_ovk);
    let mut decrypted = Vec::new();

    if let Some(bundle) = tx.sapling_bundle() {
        for output in bundle.shielded_outputs() {
            if let Some((note, address, memo_bytes)) =
                try_sapling_output_recovery(&sapling_ovk, output, Zip212Enforcement::On)
            {
                decrypted.push(DecryptedShieldedOutput {
                    pool: ShieldedPool::Sapling,
                    address: address.encode(&network),
                    amount: note.value().inner(),
                    memo: memo_bytes_to_string(&memo_bytes)?,
                });
            }
        }
    }

    // Orchard and Ironwood share Orchard-protocol keys (ZIP 229) and differ by
    // BundleVersion / note plaintext version. recover_outputs_with_ovks picks
    // OrchardDomain vs IronwoodDomain from the bundle; report both under the same
    // pool tag (the FFI enum only labels origin).
    for bundle in [tx.orchard_bundle(), tx.ironwood_bundle()]
        .into_iter()
        .flatten()
    {
        for (_, _, note, address, memo_bytes) in
            bundle.recover_outputs_with_ovks(std::slice::from_ref(&orchard_ovk))
        {
            decrypted.push(DecryptedShieldedOutput {
                pool: ShieldedPool::Orchard,
                address: encode_orchard_address(address, network),
                amount: note.value().inner(),
                memo: memo_bytes_to_string(&memo_bytes)?,
            });
        }
    }

    Ok(decrypted)
}

pub fn memo_bytes_to_string(raw: &[u8; 512]) -> Result<String, ZecError> {
    let memo_bytes =
        MemoBytes::from_bytes(raw).map_err(|e| ZecError::GenericError(format!("invalid memo: {e}")))?;
    match Memo::try_from(&memo_bytes) {
        Ok(Memo::Empty) => Ok(String::new()),
        Ok(Memo::Text(text)) => {
            let s: String = text.into();
            Ok(s)
        }
        Ok(Memo::Arbitrary(bytes)) => Ok(format!("0x{}", hex::encode(bytes.as_ref()))),
        Ok(Memo::Future(_)) => Ok(format!("0x{}", hex::encode(memo_bytes.as_slice()))),
        Err(e) => Err(ZecError::GenericError(format!("invalid memo bytes: {e}"))),
    }
}

fn encode_orchard_address(address: orchard::Address, network: Network) -> String {
    let receiver = UnifiedReceiver::Orchard(address);
    receiver
        .to_zcash_address(network.network_type())
        .to_string()
}

#[cfg(test)]
mod tests {
    use super::*;

    use nonempty::NonEmpty;
    use orchard::{
        keys::{FullViewingKey, Scope, SpendingKey},
        note::{
            ExtractedNoteCommitment, Note, NoteVersion, Nullifier, RandomSeed, Rho,
            TransmittedNoteCiphertext,
        },
        note_encryption::{IronwoodDomain, IronwoodNoteEncryption, OrchardDomain},
        primitives::redpallas::{self, Binding, SpendAuth},
        value::{NoteValue, ValueCommitTrapdoor, ValueCommitment},
        Action, Anchor, Bundle, Proof,
    };
    use orchard::bundle::{Authorized, BundleVersion, Flags};
    use rand::rngs::ChaCha20Rng;
    use rand_core::{Rng, SeedableRng};
    use zcash_note_encryption::{try_note_decryption, Domain};
    use zcash_primitives::transaction::{Authorized as TxAuthorized, TransactionData};
    use zcash_protocol::{
        consensus::{BlockHeight, BranchId},
        value::ZatBalance,
    };

    #[test]
    fn sapling_ivk_length_validation() {
        let err = try_decrypt_sapling_memo(vec![], vec![0u8; 63], 0, Network::Regtest).unwrap_err();
        assert!(
            err.to_string().contains("Invalid Sapling IVK length"),
            "unexpected error for short IVK: {err:?}"
        );

        let err = try_decrypt_sapling_memo(vec![], vec![0u8; 65], 0, Network::Regtest).unwrap_err();
        assert!(
            err.to_string().contains("Invalid Sapling IVK length"),
            "unexpected error for long IVK: {err:?}"
        );
    }

    #[test]
    fn sapling_ivk_rejects_non_canonical_field_elements() {
        let mut ivk = [0u8; 64];
        ivk.fill(0xFF); // Non-canonical field element

        let err = try_decrypt_sapling_memo(vec![], ivk.to_vec(), 0, Network::Regtest).unwrap_err();
        assert!(
            err.to_string().contains("Invalid IVK bytes"),
            "expected invalid bytes error, got {err:?}"
        );
    }

    #[test]
    fn orchard_ivk_length_validation() {
        let err = try_decrypt_orchard_memo(vec![], vec![0u8; 63], 0, Network::Regtest).unwrap_err();
        assert!(
            err.to_string().contains("Invalid Orchard IVK length"),
            "unexpected error for short IVK: {err:?}"
        );

        let err = try_decrypt_orchard_memo(vec![], vec![0u8; 65], 0, Network::Regtest).unwrap_err();
        assert!(
            err.to_string().contains("Invalid Orchard IVK length"),
            "unexpected error for long IVK: {err:?}"
        );
    }

    #[test]
    fn orchard_ivk_rejects_zero_scalar() {
        let ivk = [0u8; 64];
        // The Orchard IVK portion must be non-zero; leave diversifier key zero,
        // and use zero scalar which NonZeroPallasBase should reject.
        let err = try_decrypt_orchard_memo(vec![], ivk.to_vec(), 0, Network::Regtest).unwrap_err();
        assert!(
            err.to_string().contains("Invalid Orchard IVK bytes"),
            "expected invalid bytes error, got {err:?}"
        );
    }

    fn random_field_bytes(rng: &mut impl Rng) -> [u8; 32] {
        loop {
            let mut bytes = [0u8; 32];
            rng.fill_bytes(&mut bytes);
            // Reject the all-zero encoding; Nullifier/Rho constructors accept any
            // canonical Pallas base element and we only need a reproducible sample.
            if bytes != [0u8; 32] {
                return bytes;
            }
        }
    }

    fn signing_key<T: redpallas::SigType>(rng: &mut impl Rng) -> redpallas::SigningKey<T> {
        loop {
            let mut bytes = [0u8; 32];
            rng.fill_bytes(&mut bytes);
            if let Ok(sk) = redpallas::SigningKey::<T>::try_from(bytes) {
                return sk;
            }
        }
    }

    /// Build a consensus-invalid but parseable v6 tx whose Ironwood bundle carries a
    /// genuine V3 (ZIP 2005) note encrypted to `fvk`'s external Orchard IVK.
    fn ironwood_v6_tx_bytes(
        rng: &mut ChaCha20Rng,
        fvk: &FullViewingKey,
        memo: [u8; 512],
    ) -> (Vec<u8>, Vec<u8>) {
        let ivk = fvk.to_ivk(Scope::External);
        let ivk_bytes = ivk.to_bytes().to_vec();
        let recipient = fvk.address_at(0u32, Scope::External);

        let nf_old: Nullifier = loop {
            let bytes = random_field_bytes(rng);
            if let Some(nf) = Option::<Nullifier>::from(Nullifier::from_bytes(&bytes)) {
                break nf;
            }
        };
        // Rho::from_nf_old(nf) == Rho(nf.inner()); Rho::from_bytes reconstructs it.
        let rho = Rho::from_bytes(&nf_old.to_bytes())
            .into_option()
            .expect("nullifier bytes are a valid Pallas base element");
        let rseed = loop {
            let mut bytes = [0u8; 32];
            rng.fill_bytes(&mut bytes);
            if let Some(rseed) = Option::from(RandomSeed::from_bytes(bytes, &rho)) {
                break rseed;
            }
        };
        let note = Note::from_parts(
            recipient,
            NoteValue::from_raw(5),
            rho,
            rseed,
            NoteVersion::V3,
        )
        .into_option()
        .expect("valid Ironwood note parts");

        let cv_net = ValueCommitment::derive(
            NoteValue::from_raw(5) - NoteValue::ZERO,
            ValueCommitTrapdoor::from_bytes([0u8; 32])
                .into_option()
                .expect("zero scalar is canonical"),
        );
        let cmx = ExtractedNoteCommitment::from(note.commitment());
        let encryptor =
            IronwoodNoteEncryption::new(Some(fvk.to_ovk(Scope::External)), note, memo);
        let encrypted_note = TransmittedNoteCiphertext {
            epk_bytes: IronwoodDomain::epk_bytes(encryptor.epk()).0,
            enc_ciphertext: encryptor.encrypt_note_plaintext(),
            out_ciphertext: encryptor.encrypt_outgoing_plaintext(&cv_net, &cmx, rng),
        };

        let rsk = signing_key::<SpendAuth>(rng);
        let rk = redpallas::VerificationKey::from(&rsk);
        let action = Action::from_parts(
            nf_old,
            rk,
            cmx,
            encrypted_note,
            cv_net,
            rsk.sign(&mut *rng, &[0u8; 32]),
        )
        .expect("non-identity rk and epk");

        // OrchardDomain rejects V3 plaintexts — the bug this test guards against.
        assert!(
            try_note_decryption(
                &OrchardDomain::for_action(&action),
                &ivk.prepare(),
                &action
            )
            .is_none(),
            "OrchardDomain must not decrypt Ironwood (V3) notes"
        );

        let bundle_version = BundleVersion::ironwood_v3();
        let bsk = signing_key::<Binding>(rng);
        let ironwood_bundle = Bundle::try_from_parts(
            NonEmpty::from_vec(vec![action]).unwrap(),
            Flags::ENABLED, // spends+outputs+cross-address — valid for ironwood_v3
            ZatBalance::from_i64(5).unwrap(),
            Anchor::empty_tree(),
            Authorized::from_parts(
                Proof::new(vec![0u8; Proof::expected_proof_size(1)]),
                bsk.sign(&mut *rng, &[0u8; 32]),
            ),
            bundle_version,
        )
        .expect("canonical fake proof + Ironwood flags");

        let tx = TransactionData::<TxAuthorized>::from_parts_v6(
            BranchId::Nu6_3,
            0,
            BlockHeight::from_u32(0),
            None,
            None,
            None,
            Some(ironwood_bundle),
        )
        .freeze()
        .expect("v6 tx freeze");

        let mut tx_bytes = Vec::new();
        tx.write(&mut tx_bytes).expect("serialize v6 tx");
        (tx_bytes, ivk_bytes)
    }

    #[test]
    fn orchard_ivk_decrypts_ironwood_note_in_v6_tx() {
        let mut rng = ChaCha20Rng::from_seed([42u8; 32]);
        let sk = loop {
            let mut bytes = [0u8; 32];
            rng.fill_bytes(&mut bytes);
            if let Some(sk) = Option::<SpendingKey>::from(SpendingKey::from_bytes(bytes)) {
                break sk;
            }
        };
        let fvk = FullViewingKey::from(&sk);
        let memo = [7u8; 512];

        let (tx_bytes, ivk_bytes) = ironwood_v6_tx_bytes(&mut rng, &fvk, memo);

        // Regtest NU6.3 activates at height 6; v6 reads the branch id from the tx
        // header, but pass a post-activation height for realism.
        let decrypted = try_decrypt_orchard_memo(tx_bytes, ivk_bytes, 6, Network::Regtest)
            .expect("decrypt must not error")
            .expect("Orchard IVK must decrypt the Ironwood note");
        assert_eq!(decrypted, memo);
    }
}
