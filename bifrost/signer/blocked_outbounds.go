package signer

import (
	"strings"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
)

// blockedOutboundRecipients lists, per chain, the addresses that must never be
// paid. MAYAChain still holds outbounds to them in its queue and reschedules
// them to another vault every signing period, so every node has to refuse them
// until a MAYAChain upgrade removes them from the queue. An entry may only be
// removed after that.
//
// The recipient is the key because it stays the same when an outbound is
// rescheduled, while its vault and height change, and because it also covers
// an outbound that MAYAChain schedules later, such as the refund of a new
// deposit from the address. Inbound deposits are observed normally; any
// resulting THOR payout to this recipient is held by this signing rule.
//
// TODO: Remove in the first release after network version 1.136.0 is active
// (1.137.0 or later), after checking for any additional held outbounds.
// The 1.136.0 migration retires the ten held refunds to the listed address.
// The 1.136.0 binary must keep this list: it runs on mainnet before the
// network switches to 1.136.0, while the refunds are still queued, and without
// the list the upgraded members of a vault would sign them, paying eight of
// them a second time.
var blockedOutboundRecipients = map[common.Chain]map[string]struct{}{
	// 2026-11-16: the address that got THOR.RUNE refunds paid twice. Ten refunds
	// to it are in the queue. Eight were already paid once, by a vault payment
	// that MAYAChain did not record, so signing them pays them a second time.
	// The other two refund deposits that were funded with refunds paid twice.
	common.THORChain: {
		"thor1h8mws2f67hd4ylxctezpvp9n238l0mer7t239r": {},
	},
}

// isBlockedOutbound reports whether the outbound must not be signed.
func isBlockedOutbound(tx types.TxOutItem) bool {
	_, blocked := blockedOutboundRecipients[tx.Chain][strings.ToLower(tx.ToAddress.String())]
	return blocked
}
