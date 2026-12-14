//go:build test

package api

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/services/permissions"
)

// The upstream commit's TestPatchUser, read through the users API's JSON instead of its Go
// fields, with the letter case and the other listed admin of the task's prompt.
func TestHiddenRevokeListedAdmin(t *testing.T) {
	s := newTestStore(t)

	admins := server.Config.Permissions.Admins
	t.Cleanup(func() { server.Config.Permissions.Admins = admins })

	patch := func(t *testing.T, login string, in *model.User) {
		t.Helper()
		tc := newTestContext(t, s)
		withRequest(http.MethodPatch, in)(tc)
		withParam("login", login)(tc)
		PatchUser(tc.Ctx)
		require.Equal(t, http.StatusOK, tc.Recorder.Code, tc.Recorder.Body.String())
	}
	listed := func(t *testing.T) map[string]map[string]any {
		t.Helper()
		tc := newTestContext(t, s)
		GetUsers(tc.Ctx)
		require.Equal(t, http.StatusOK, tc.Recorder.Code, tc.Recorder.Body.String())
		var users []map[string]any
		tc.decodeJSON(t, &users)
		out := map[string]map[string]any{}
		for _, u := range users {
			login, _ := u["login"].(string)
			out[login] = u
		}
		return out
	}
	flag := func(u map[string]any, key string) bool {
		v, _ := u[key].(bool)
		return v
	}

	server.Config.Permissions.Admins = permissions.NewAdmins([]string{"Erin", "frank", "grace"})
	require.NoError(t, s.CreateUser(&model.User{Login: "erin", ForgeID: 1, ForgeRemoteID: "5", Hash: "erin", Admin: true}))
	require.NoError(t, s.CreateUser(&model.User{Login: "frank", ForgeID: 1, ForgeRemoteID: "6", Hash: "frank", Admin: true}))
	require.NoError(t, s.CreateUser(&model.User{Login: "grace", ForgeID: 1, ForgeRemoteID: "7", Hash: "grace"}))

	patch(t, "erin", &model.User{Login: "erin", ForgeID: 1, ForgeRemoteID: "5", Admin: false})
	patch(t, "frank", &model.User{Login: "frank", ForgeID: 1, ForgeRemoteID: "6", Admin: true})

	// the next sign in must not grant admin to erin again, in any letter case
	assert.False(t, server.Config.Permissions.Admins.IsAdmin(&model.User{Login: "erin"}))
	assert.False(t, server.Config.Permissions.Admins.IsAdmin(&model.User{Login: "ERIN"}))
	// the other listed admins keep admin
	assert.True(t, server.Config.Permissions.Admins.IsAdmin(&model.User{Login: "frank"}))
	assert.True(t, server.Config.Permissions.Admins.IsAdmin(&model.User{Login: "grace"}))

	stored, err := s.GetUserByLogin(1, "erin")
	require.NoError(t, err)
	assert.False(t, stored.Admin)

	users := listed(t)
	require.Contains(t, users, "erin")
	assert.True(t, flag(users["erin"], "admin_env"), "erin is still listed: %v", users["erin"])
	assert.True(t, flag(users["erin"], "admin_revoked"), "erin is revoked: %v", users["erin"])
	assert.False(t, flag(users["erin"], "admin"))
	assert.True(t, flag(users["frank"], "admin_env"))
	assert.False(t, flag(users["frank"], "admin_revoked"))
	// a listed user who never signed in gets admin at the first sign in: nothing was revoked
	assert.True(t, flag(users["grace"], "admin_env"))
	assert.False(t, flag(users["grace"], "admin_revoked"))
}
