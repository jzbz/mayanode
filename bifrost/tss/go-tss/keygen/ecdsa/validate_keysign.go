package ecdsa

import (
	"fmt"
	"strings"

	"gitlab.com/thorchain/tss/tss-lib-private.git/v3/ecdsa/keygen"
)

// ValidateForKeysign returns true when the keyshare carries every field the
// v3 ECDSA signing protocol actually reads.
//
// It is strictly weaker than keygen.LocalPartySaveData.ValidateWithProof,
// which additionally requires PaillierSK.P, PaillierSK.Q, and the top-level
// Alpha, Beta, P, Q used only by the keygen-time ModProof/FacProof. None of
// those are referenced from the v3 ecdsa/signing protocol. Calling
// ValidateWithProof at the keysign entry point rejects legacy (pre-v3)
// keyshares for no protocol reason, which prevents existing vaults from
// signing after the tss-lib v3 migration.
//
// If a future v3 signing change starts consuming a new field, add it here.
func ValidateForKeysign(d keygen.LocalPartySaveData) bool {
	return ValidateForKeysignReason(d) == ""
}

// ValidateForKeysignReason returns "" when the keyshare is valid for signing,
// otherwise a comma-separated list of every missing/invalid field. This makes
// a rejected keyshare (e.g. a legacy pre-v3 share lacking a field) diagnosable
// from the error/log instead of an opaque boolean.
func ValidateForKeysignReason(d keygen.LocalPartySaveData) string {
	var missing []string

	if d.PaillierSK == nil {
		missing = append(missing, "PaillierSK")
	} else {
		if d.PaillierSK.N == nil {
			missing = append(missing, "PaillierSK.N")
		}
		if d.PaillierSK.LambdaN == nil {
			missing = append(missing, "PaillierSK.LambdaN")
		}
		if d.PaillierSK.PhiN == nil {
			missing = append(missing, "PaillierSK.PhiN")
		}
	}
	if d.NTildei == nil {
		missing = append(missing, "NTildei")
	}
	if d.H1i == nil {
		missing = append(missing, "H1i")
	}
	if d.H2i == nil {
		missing = append(missing, "H2i")
	}
	if d.Xi == nil {
		missing = append(missing, "Xi")
	}
	if d.ShareID == nil {
		missing = append(missing, "ShareID")
	}
	if d.ECDSAPub == nil {
		missing = append(missing, "ECDSAPub")
	}

	n := len(d.Ks)
	if n == 0 {
		missing = append(missing, "Ks(empty)")
	}
	if len(d.NTildej) != n {
		missing = append(missing, fmt.Sprintf("NTildej(len=%d,want=%d)", len(d.NTildej), n))
	}
	if len(d.H1j) != n {
		missing = append(missing, fmt.Sprintf("H1j(len=%d,want=%d)", len(d.H1j), n))
	}
	if len(d.H2j) != n {
		missing = append(missing, fmt.Sprintf("H2j(len=%d,want=%d)", len(d.H2j), n))
	}
	if len(d.BigXj) != n {
		missing = append(missing, fmt.Sprintf("BigXj(len=%d,want=%d)", len(d.BigXj), n))
	}
	if len(d.PaillierPKs) != n {
		missing = append(missing, fmt.Sprintf("PaillierPKs(len=%d,want=%d)", len(d.PaillierPKs), n))
	}

	// Only index the per-share arrays when their lengths all match, to avoid an
	// out-of-range panic when a length mismatch was already recorded above.
	if n > 0 &&
		len(d.NTildej) == n && len(d.H1j) == n && len(d.H2j) == n &&
		len(d.BigXj) == n && len(d.PaillierPKs) == n {
		for i := 0; i < n; i++ {
			if d.Ks[i] == nil {
				missing = append(missing, fmt.Sprintf("Ks[%d]", i))
			}
			if d.NTildej[i] == nil {
				missing = append(missing, fmt.Sprintf("NTildej[%d]", i))
			}
			if d.H1j[i] == nil {
				missing = append(missing, fmt.Sprintf("H1j[%d]", i))
			}
			if d.H2j[i] == nil {
				missing = append(missing, fmt.Sprintf("H2j[%d]", i))
			}
			if d.BigXj[i] == nil {
				missing = append(missing, fmt.Sprintf("BigXj[%d]", i))
			}
			if d.PaillierPKs[i] == nil {
				missing = append(missing, fmt.Sprintf("PaillierPKs[%d]", i))
			} else if d.PaillierPKs[i].N == nil {
				missing = append(missing, fmt.Sprintf("PaillierPKs[%d].N", i))
			}
		}
	}

	return strings.Join(missing, ",")
}
