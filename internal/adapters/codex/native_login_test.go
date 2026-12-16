package codex

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeLoginUsesExistingHomeAndOpenAIWithoutProviderKey(t *testing.T) {
	source := `#!/usr/bin/python3
import json,sys,os
if '--version' in sys.argv:print('codex-cli fixture');sys.exit()
assert os.environ['CODEX_HOME'].endswith('native-home')
assert not os.environ.get('ANYBOT_PROVIDER_KEY')
assert not any('model_providers.anybot=' in x for x in sys.argv)
assert not any('model_providers.openai' in x for x in sys.argv), 'reserved native provider override breaks pinned CLI startup'
for line in sys.stdin:
 r=json.loads(line);p=r.get('params',{});m=r.get('method');v={}
 if m=='account/read':v={'account':{'type':'chatgpt','email':'private@example.invalid'}}
 if m in ('thread/start','thread/resume'):
  assert p['modelProvider']=='openai'
  v={'thread':{'id':p.get('threadId','native-thread')},'model':p['model'],'modelProvider':'openai','cwd':p['cwd']}
 if 'id' in r:print(json.dumps({'id':r['id'],'result':v}),flush=True)
`
	root := t.TempDir()
	binary := filepath.Join(root, "codex")
	if os.WriteFile(binary, []byte(source), 0700) != nil {
		t.Fatal("fixture write")
	}
	home := filepath.Join(root, "native-home")
	if os.Mkdir(home, 0700) != nil {
		t.Fatal("fixture home")
	}
	hash := sha256.Sum256([]byte(source))
	p := domain.Profile{ID: "native", Engine: "codex", Provider: "openai", Model: "native-model", RuntimeExecutable: binary, RuntimeVersion: "fixture", RuntimeSHA256: fmt.Sprintf("%x", hash), StateRoot: root, AuthMode: "local_login", AuthStateDir: home, ConnectionMode: "native_login"}
	a := New(func(domain.Profile) (string, error) { t.Fatal("native login requested provider key"); return "", nil })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer a.Close(ctx)
	s, err := a.Open(ctx, domain.Session{ID: "s", AppID: "a", ChannelID: "c", Profile: p, WorkspaceDir: root})
	if err != nil || s.NativeID != "native-thread" {
		t.Fatalf("native open: %v", err)
	}
	if _, err = a.Resume(ctx, s); err != nil {
		t.Fatal(err)
	}
	p.ID = "missing"
	p.AuthStateDir = filepath.Join(root, "missing-account")
	if _, err = a.Ready(ctx, p); err == nil {
		t.Fatal("missing auth environment accepted")
	}
	if _, err = os.Stat(p.AuthStateDir); !os.IsNotExist(err) {
		t.Fatal("created empty authentication directory")
	}
}
