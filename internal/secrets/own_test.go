package secrets

import (
	"slices"
	"testing"
)

func TestOwn(t *testing.T) {
	for name, want := range map[string]bool{
		"JK_REPO_CORP_TOKEN": true, "jk_repo_corp_password": true, "JK_REPO_S3_SECRET_KEY": true,
		"JK_REPO_CORP_TOKEN_FILE": true, "JK_GITHUB_TOKEN": true, "JK_GPG_PASSPHRASE": true,
		"JK_CACHE_REMOTE_TOKEN": true, "JK_CACHE_KEY_SEED": true, "JK_RELEASE_SIGNING_KEY": true,
		"JK_REPO_CORP_HOST": false, "JK_REPO_CORP_REGION": false, "GITHUB_TOKEN": false,
		"JK_HOME": false, "JK_CACHE_REMOTE": false, "PATH": false, "AWS_SECRET_ACCESS_KEY": false,
	} {
		if Own(name) != want {
			t.Errorf("Own(%s) = %v, want %v", name, !want, want)
		}
	}
	if !DaemonOnly("jk_cache_remote_token") || DaemonOnly("JK_GPG_PASSPHRASE") || !PublishOnly("JK_GPG_PASSPHRASE") {
		t.Error("DaemonOnly / PublishOnly")
	}
	env := []string{"PATH=/bin", "JK_REPO_X_TOKEN=t", "JK_GPG_PASSPHRASE=p", "GITHUB_TOKEN=g"}
	if got := WithoutOwn(env, []string{"jk_gpg_passphrase"}); !slices.Equal(got, []string{"PATH=/bin", "JK_GPG_PASSPHRASE=p", "GITHUB_TOKEN=g"}) {
		t.Errorf("WithoutOwn = %v", got)
	}
}
