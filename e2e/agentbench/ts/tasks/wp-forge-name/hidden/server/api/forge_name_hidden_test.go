//go:build test

package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

// The forge's name through the API's JSON only: the task names the JSON field, not the Go one.
func hiddenForgeJSON(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(b, &out))
	return out
}

func hiddenForge(t *testing.T, raw string) *model.Forge {
	t.Helper()
	f := new(model.Forge)
	require.NoError(t, json.Unmarshal([]byte(raw), f))
	return f
}

func TestHiddenForgeName(t *testing.T) {
	t.Run("post stores the name", func(t *testing.T) {
		c, rec, _store := newForgeCtx(t, http.MethodPost, map[string]any{
			"type": "github", "url": "https://github.com", "name": "Acme GitHub", "oauth_client_secret": "s",
		})
		var created *model.Forge
		_store.On("ForgeCreate", mock.Anything).Run(func(args mock.Arguments) {
			created, _ = args.Get(0).(*model.Forge)
		}).Return(nil)
		PostForge(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NotNil(t, created)
		assert.Equal(t, "Acme GitHub", hiddenForgeJSON(t, created)["name"])
	})

	t.Run("patch updates the name", func(t *testing.T) {
		c, rec, _store := newForgeCtx(t, http.MethodPatch, map[string]any{
			"type": "github", "url": "https://github.com", "name": "Renamed forge",
		})
		c.Params = gin.Params{{Key: "forge_id", Value: "1"}}
		_store.On("ForgeGet", int64(1)).Return(hiddenForge(t, `{"id":1,"type":"github","url":"https://github.com","name":"Old name"}`), nil)
		var updated *model.Forge
		_store.On("ForgeUpdate", mock.Anything).Run(func(args mock.Arguments) {
			updated, _ = args.Get(0).(*model.Forge)
		}).Return(nil)
		PatchForge(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NotNil(t, updated)
		assert.Equal(t, "Renamed forge", hiddenForgeJSON(t, updated)["name"])
	})

	t.Run("the public list has the name, and no name when empty", func(t *testing.T) {
		c, rec, _store := newForgeCtx(t, http.MethodGet, nil)
		_store.On("ForgeList", mock.Anything).Return([]*model.Forge{
			hiddenForge(t, `{"id":1,"type":"github","url":"https://github.com","name":"Acme GitHub","client":"id"}`),
			hiddenForge(t, `{"id":2,"type":"gitea","url":"https://gitea.example.com"}`),
		}, nil)
		GetForges(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var got []map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		require.Len(t, got, 2)
		assert.Equal(t, "Acme GitHub", got[0]["name"])
		assert.NotContains(t, got[0], "client", "the public copy stays without OAuth details")
		assert.NotContains(t, got[1], "name")
	})
}
