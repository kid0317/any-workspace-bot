package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIndependentRestartHelperPreservesLiteralRuntimePath(t *testing.T) {
	root := t.TempDir()
	runtimeDir := filepath.Join(root, "runtime with space $literal")
	if err := os.Mkdir(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		filepath.Join(runtimeDir, "synthetic-runtime"): "#!/bin/sh\nexit 0\n",
		filepath.Join(root, "helper-cli"):              "#!/bin/sh\nexec synthetic-runtime\n",
		filepath.Join(root, "systemd-run"): `#!/usr/bin/python3
import sys,subprocess
# A transient user unit starts with the manager environment, not its caller's.
env={'PATH':'/usr/bin:/bin'}
for i,arg in enumerate(sys.argv[1:],1):
 if arg.startswith('--setenv=PATH='):env['PATH']=arg.split('=',2)[2]
 if not arg.startswith('--'):
  sys.exit(subprocess.run(sys.argv[i:],env=env).returncode)
sys.exit(2)
`,
	} {
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", root+":"+runtimeDir+":/usr/bin:/bin")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := restartHelperCommand(ctx, root, filepath.Join(root, "helper-cli"), "fixture-config", "fixture-env", "fixture-ticket")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("transient helper lost runtime PATH: %v %s", err, output)
	}
}
