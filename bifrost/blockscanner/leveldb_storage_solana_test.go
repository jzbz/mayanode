package blockscanner

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/syndtr/goleveldb/leveldb"

	"gitlab.com/mayachain/mayanode/config"
)

func TestSolanaScanStatusRoundTrip(t *testing.T) {
	s, err := NewBlockScannerStorageSolana("", config.LevelDBOptions{})
	require.NoError(t, err)
	defer s.Close()

	_, err = s.GetScanStatus("vault")
	require.True(t, errors.Is(err, leveldb.ErrNotFound))
	_, err = s.GetScanPos()
	require.True(t, errors.Is(err, leveldb.ErrNotFound))

	want := SolanaAccountScanStatus{LastSignature: "AbCdEf", LastSignatureSlot: 7, LastSlot: 9}
	require.NoError(t, s.SetScanStatus("vault", want))
	got, err := s.GetScanStatus("vault")
	require.NoError(t, err)
	require.Equal(t, want, got)

	require.NoError(t, s.SetScanPos(123456789))
	pos, err := s.GetScanPos()
	require.NoError(t, err)
	require.Equal(t, uint64(123456789), pos)
}

// Short or corrupt values are errors, never a panic.
func TestSolanaScanStatusCorruptValues(t *testing.T) {
	s, err := NewBlockScannerStorageSolana("", config.LevelDBOptions{})
	require.NoError(t, err)
	defer s.Close()

	for _, v := range [][]byte{{}, {1}, []byte("12345678"), []byte("{")} {
		require.NoError(t, s.GetInternalDb().Put([]byte(accountScanStatusKey("vault")), v, nil))
		require.NotPanics(t, func() {
			_, err = s.GetScanStatus("vault")
		})
		require.Error(t, err)
	}
	require.NoError(t, s.GetInternalDb().Put([]byte(ScanPosKey), []byte{}, nil))
	_, err = s.GetScanPos()
	require.Error(t, err)
}
