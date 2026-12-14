package collection

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestCollectionKeyringFirstStartAndRecovery(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.AutoMigrate(&models.MonitorCredential{}, &models.MonitorPublication{}, &models.MonitorProbe{}))

	path := filepath.Join(t.TempDir(), "secrets", "collection-keys.json")
	var keys [4]*Keyring
	var errs [4]error
	var starters sync.WaitGroup
	for i := range keys {
		starters.Go(func() { keys[i], errs[i] = LoadOrCreateKeyring(db, path) })
	}
	starters.Wait()
	for i := range keys {
		require.NoError(t, errs[i])
		require.Equal(t, keys[0], keys[i])
	}
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0600), info.Mode().Perm())
	other, err := LoadOrCreateKeyring(db, filepath.Join(t.TempDir(), "collection-keys.json"))
	require.NoError(t, err)
	require.NotEqual(t, keys[0].Keys, other.Keys)

	sealed, id, err := keys[0].Seal([]byte("test value"), "credential:test")
	require.NoError(t, err)
	require.NoError(t, db.Create(&models.MonitorCredential{ID: "test", Ciphertext: models.MonitorText(sealed), KeyID: id}).Error)
	reloaded, err := LoadOrCreateKeyring(db, path)
	require.NoError(t, err)
	plaintext, err := reloaded.Open(sealed, id, "credential:test")
	require.NoError(t, err)
	require.Equal(t, "test value", string(plaintext))

	require.NoError(t, os.WriteFile(path, []byte("malformed"), 0600))
	_, err = LoadOrCreateKeyring(db, path)
	require.ErrorContains(t, err, "invalid collection key file")
	require.NoError(t, os.Remove(path))
	_, err = LoadOrCreateKeyring(db, path)
	require.ErrorContains(t, err, "restore the original key file")
	require.NoFileExists(t, path)
}
