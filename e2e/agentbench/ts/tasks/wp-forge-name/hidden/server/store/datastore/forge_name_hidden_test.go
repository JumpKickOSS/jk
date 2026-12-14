package datastore

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

// The database keeps a forge's name (read through the API's JSON field).
func TestHiddenForgeNameStored(t *testing.T) {
	store, closer := newTestStore(t, new(model.Forge), new(model.Repo), new(model.User))
	defer closer()

	f := new(model.Forge)
	require.NoError(t, json.Unmarshal([]byte(`{"type":"github","url":"https://github.com","name":"Acme GitHub"}`), f))
	require.NoError(t, store.ForgeCreate(f))

	got, err := store.ForgeGet(f.ID)
	require.NoError(t, err)
	b, err := json.Marshal(got)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(b, &out))
	assert.Equal(t, "Acme GitHub", out["name"])
}
