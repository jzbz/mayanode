import requests
from decimal import Decimal

from chains.aliases import aliases_cardano, get_aliases, get_alias_address
from chains.chain import GenericChain
from utils.common import Coin, HttpClient, get_cacao_asset, Asset

CACAO = get_cacao_asset()


class MockCardano(HttpClient):
    def __init__(self, base_url):
        super().__init__(base_url)
        self.url = base_url

    default_gas = 170000  # 170,000 lovelace (~0.17 ADA) - matches MinTransactionFee
    block_stats = {
        "tx_fixed": 155381,
        "tx_rate": 44,
    }

    @classmethod
    def get_address_from_pubkey(cls, pubkey):
        """
        Get Cardano address from an ed25519 public key.

        NOTE: Cardano uses ed25519, not secp256k1. The pubkey parameter from
        MAYAChain vaults is typically secp256k1, so direct derivation is not
        possible. For smoke tests, the vault address should be obtained from
        the vault's pre-computed addresses via the API instead.

        :param string pubkey: public key (ed25519 expected, but secp256k1 provided)
        :returns: empty string (not implemented)
        """
        # TODO: Implement ed25519 -> Cardano address derivation if needed
        # This would require:
        # 1. Blake2b-224 hash of the ed25519 public key
        # 2. Add payment address header (0x61 for testnet, 0x01 for mainnet)
        # 3. Bech32 encode with "addr_test" or "addr" prefix
        return ""

    def set_vault_address_by_pubkey(self, pubkey):
        self.set_vault_address(self.get_address_from_pubkey(pubkey))

    def set_vault_address(self, addr):
        aliases_cardano["VAULT"] = addr

    def req(self, method='GET', endpoint='/status', data=None):
        try:
            response = requests.request(
                method=method.upper(),
                url=self.url + endpoint,
                json=data if data else None,
                timeout=30
            )
            response.raise_for_status()
            return response.json()
        except requests.exceptions.RequestException as e:
            print(f"Error making {method} request: {e}")
        except KeyError as e:
            print(f"Error parsing JSON response: {e}")
        except ValueError as e:
            print(f"Error: Response was not valid JSON: {e}")
        return None

    def get_block_height(self):
        return self.req('GET', '/status')['node']['block']

    def get_block_hash(self, block_height):
        """
        Get the block hash for a height
        """
        block = self.req('GET', f'/block/{int(block_height)}')
        return block.get('hash') if block else None

    def set_block(self, block_height):
        """
        Set head for reorg (invalidate blocks after this height)
        """
        return self.req('POST', f'/reorg/{int(block_height)}')

    def get_balance(self, address):
        unspents = self.req('GET', '/utxo/' + address)
        return int(sum(u["value"] for u in unspents))

    def transfer(self, txn):
        if not isinstance(txn.coins, list):
            txn.coins = [txn.coins]

        if txn.to_address in get_aliases():
            txn.to_address = get_alias_address(txn.chain, txn.to_address)

        if txn.from_address in get_aliases():
            txn.from_address = get_alias_address(txn.chain, txn.from_address)

            # update memo with actual address (over alias name)
            is_synth = txn.is_synth()
            for alias in get_aliases():
                chain = txn.chain
                asset = txn.get_asset_from_memo()
                if asset:
                    chain = asset.get_chain()
                # we use CACAO BNB address to identify a cross chain liqudity provision
                if txn.memo.startswith("ADD") or is_synth:
                    chain = CACAO.get_chain()
                addr = get_alias_address(chain, alias)
                txn.memo = txn.memo.replace(alias, addr)

            # create transaction
            amount = float(txn.coins[0].amount / Coin.ONE)
            tx_out_dest = {txn.to_address: amount}
            tx_out_op_return = {"data": txn.memo.encode().hex()}

            # get unspents UTXOs
            address = txn.from_address
            # add more for fee
            min_amount = float(amount + (self.default_gas / Coin.ONE))
            unspents = self.call(
                "listunspent", 1, 9999, [str(address)], True, {
                    "minimumAmount": min_amount}
            )
            if len(unspents) == 0:
                raise Exception(
                    f"Cannot transfer. No ADA UTXO available for {address}")

            # choose the first UTXO
            unspent = unspents[0]
            tx_in = [{"txid": unspent["txid"], "vout": unspent["vout"]}]
            tx_out = [tx_out_dest]

            # create change output if needed
            amount_utxo = float(unspent["amount"])
            amount_change = Decimal(amount_utxo) - Decimal(min_amount)
            if amount_change > 0:
                if "SEED" in txn.memo:
                    amount_change -= Decimal(self.default_gas / Coin.ONE)
                tx_out.append({txn.from_address: round(float(amount_change), 8)})

            tx_out.append(tx_out_op_return)

            tx = self.call("createrawtransaction", tx_in, tx_out)
            tx = self.call("signrawtransactionwithwallet", tx)
            txn.id = self.call("sendrawtransaction", tx["hex"]).upper()
            txn.gas = [Coin("ADA.ADA", self.default_gas)]




class Cardano(GenericChain):
    name = "Cardano"
    chain = "ADA"
    coin = Asset("ADA.ADA")
    cacao_fee = 2000000

    @classmethod
    def _calculate_gas(cls, pool, txn):
        if pool is None:
            return Coin(cls.coin, MockCardano.default_gas)

        cardano_amount = pool.get_cacao_in_asset(int(cls.cacao_fee / 2))
        return Coin(cls.coin, cardano_amount)
