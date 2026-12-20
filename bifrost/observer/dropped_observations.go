package observer

import (
	"strings"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
)

// droppedObservations lists, per chain, the txs whose observation is not sent
// to MAYAChain.
//
// 2026-11-16, THOR: fifteen vault payouts that MAYAChain never recorded,
// because their observations were stuck on every node's deck. Sent now, each
// would arrive as an outbound with no open item in the outbound queue.
// MAYAChain treats that as theft: it slashes the bond of the vault's members
// and halts the chain under an admin lock. A MAYAChain upgrade debits the two
// vaults for these payouts instead.
//
// Until that upgrade MAYAChain's record of the two vaults is too high by these
// payouts and their gas. The solvency reporter carries an allowance for exactly
// that amount (exinfo.solvencyAllowances); the two lists have to stay in step
// and come out together.
//
// TODO: Remove in the first release after network version 1.136.0 is active
// (1.137.0 or later), together with exinfo.solvencyAllowances. The 1.136.0
// migration debits vault ...3tcm by 39,440.68245687 RUNE and vault ...8zt8 by
// 4,706.87262533 RUNE for these payouts and their gas; after that, a late
// observation of them only costs the sending node a slash point. A node drops
// the observations from its deck the first time it runs this list, but a node
// that never ran it would still send them. The 1.136.0 binary must keep the
// list: it runs on mainnet before the network switches to 1.136.0.
var droppedObservations = map[common.Chain]map[string]struct{}{
	common.THORChain: {
		// paid by vault ...3tcm
		"8A53A7A978FCF641765364013A0E99600E06C3FE25E75CDA6C62EFF7A59DB978": {},
		"A2E7CF6BD92F26030DD3FD48B492D37892BD2A0825769C5457C179DF9C131D95": {},
		"A548F4070AD3EB7E26364BF86BE6CCEE0528BCEC4F26BC7DC29424B0978A2ACC": {},
		"D2A8322A7CC4943A1D7A5D7DBB1D7A3734360F9B7FE72D0B4179EF6668026564": {},
		"A3F1BF2CE170B6FAB6FBDC6BED5CDEBE484693C0DDD206AB226C8906D15C0F8F": {},
		"2C6BD907241F405B6CF8C760CF9850A3620FA7F669FA74BF5CAABE352E035715": {},
		"D0AB01BB936A196AD657219A47F91E9E7FBBA3D259EF03D70FEA29BD8D560C21": {},
		"D3A405E6C5387A89A1371BA6F6A60F6212DDF9EB34BCD82CDA9788AB187F6640": {},
		"568E05252E8C1438C451BFB3C306167F2BC841836538C5D692539B1902E9179F": {},
		"A0FC318ADBA4C3D617D25C48729B2309AEDE2BD4B30BD02AC7A950EAB84A59D6": {},
		"12D3CDD04F32818C18AD95F138FCD62152B9784D1603D6ED3ADFD388B3E75E4B": {},
		"7288B2614F5F4191FF2DE47BCEE2811BBEF92E6BBFAAC6FC0A57908A5A13897B": {},
		"A8FC1E078B6706186E6E883DFE6D4EF704C6AD3C63498C1E613E7F6BA5D1406C": {},
		// paid by vault ...8zt8
		"2B7F5AC5207AE8D8DD440585DEB65A751F7249BC669231C9BD8DA87D9A0580D0": {},
		"2A26627081BC7683CC25A766D0EF397A139F81B08ED9AD16B0C48F6A668C91B4": {},
	},
}

// isDroppedObservation reports whether the item's observation is not to be sent.
func isDroppedObservation(chain common.Chain, item *types.TxInItem) bool {
	if item == nil {
		return false
	}
	_, dropped := droppedObservations[chain][strings.ToUpper(item.Tx)]
	return dropped
}
