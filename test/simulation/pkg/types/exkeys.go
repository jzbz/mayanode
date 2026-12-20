package types

import (
	"errors"
	"fmt"

	//	zectxscript "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/txscript"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
)

// //////////////////////////////////////////////////////////////////////////////////////
// ZEC Specific Functions
// //////////////////////////////////////////////////////////////////////////////////////
//
// ExKeys extends the base mayaclient.Keys with functionality to manage
// Zcash Unified Account keys for the lifetime of the object.
// The Zcash account data is held in memory only and is NOT persisted.
type ExKeys struct {
	*mayaclient.Keys
	ZecAccount *zec.ZecAccount
}

func NewExKeys(baseKeys *mayaclient.Keys) *ExKeys {
	return &ExKeys{
		Keys:       baseKeys,
		ZecAccount: nil, // Initially, no Zcash account is loaded
	}
}

// SetZecAccountFromMnemonic derives a full Zcash account from a mnemonic
// and stores it in memory for the lifetime of this ExKeys instance.
func (exk *ExKeys) DeriveZecAccountFromMnemonic(mnemonic string) error {
	account, err := zec.DeriveAccountFromMnemonic(mnemonic, zec.NetworkRegtest)
	if err != nil {
		return fmt.Errorf("failed to derive zcash account from mnemonic: %w", err)
	}

	exk.ZecAccount = &account
	return nil
}

func (exk *ExKeys) GetZecAccount() *zec.ZecAccount {
	return exk.ZecAccount
}

func (exk *ExKeys) GetZECAddress(zecAddressKind zec.AddressKind) (common.Address, error) {
	if exk == nil || exk.ZecAccount == nil {
		return common.NoAddress, errors.New("ZEC account not initialized")
	} else {
		switch zecAddressKind {
		case zec.Transparent:
			return common.NewAddress(exk.ZecAccount.Transparent, common.LatestVersion)
		case zec.TEX:
			return common.NewAddress(exk.ZecAccount.Tex, common.LatestVersion)
		case zec.Unified:
			return common.NewAddress(exk.ZecAccount.Unified, common.LatestVersion)
		case zec.Sapling:
			return common.NewAddress(exk.ZecAccount.Sapling, common.LatestVersion)
		case zec.Orchard:
			return common.NewAddress(exk.ZecAccount.Orchard, common.LatestVersion)
		}
	}
	return common.NoAddress, errors.New("invalid ZEC address type")
}

func (exk *ExKeys) IsMasterOrValidatorKey() bool {
	name := exk.GetSignerInfo().GetName()
	switch name {
	case "master", "dog", "cat", "fox", "pig":
		return true
	}
	return false
}
