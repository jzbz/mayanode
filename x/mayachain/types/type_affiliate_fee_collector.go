package types

import (
	"errors"
	"fmt"

	"github.com/blang/semver"
	ctypes "github.com/cosmos/cosmos-sdk/types"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// NewAffiliateFeeCollector creates a legacy owner-based collector for
// pre-1.135 versioned execution. Current collectors are keyed by MAYAName.
func NewAffiliateFeeCollector(owner ctypes.AccAddress, cacaoAmount cosmos.Uint) AffiliateFeeCollector {
	return AffiliateFeeCollector{
		OwnerAddress: owner,
		CacaoAmount:  cacaoAmount,
	}
}

// Valid - check whether AffiliateFeeCollector struct represent valid information
func (m *AffiliateFeeCollector) Valid(version semver.Version) error {
	switch {
	case version.GTE(semver.MustParse("1.135.0")): // zly/mayaname-affiliate-collectors
		return m.validV135()
	default:
		return m.validV1()
	}
}

func (m *AffiliateFeeCollector) validV135() error {
	// The legacy SDK Uint decoder accepts negative values, and a missing amount
	// can leave its backing integer nil. Parsing the safe string representation
	// checks both cases without invoking arithmetic on malformed state.
	if _, err := ctypes.ParseUint(m.CacaoAmount.String()); err != nil {
		return fmt.Errorf("invalid affiliate fee collector amount: %w", err)
	}
	if m.Name != "" {
		if !m.OwnerAddress.Empty() {
			return errors.New("named affiliate fee collector cannot have an owner address")
		}
		return nil
	}
	if m.OwnerAddress.Empty() {
		return errors.New("affiliate fee collector name or legacy owner address can't be empty")
	}
	if err := cosmos.VerifyAddressFormat(m.OwnerAddress); err != nil {
		return cosmos.ErrInvalidAddress(m.OwnerAddress.String())
	}
	return nil
}
