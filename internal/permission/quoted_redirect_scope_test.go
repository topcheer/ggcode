package permission

import "testing"

// The command from the maintainer's second screenshot (v1.3.306): an opkg probe
// in a throwaway container. Its only redirect to a sensitive path sits inside
// the script handed to `docker run ... sh -c '...'`, where it writes the
// container's own /etc - it never touches this host.
const dockerQuotedRedirectCommand = `# Complete opkg install log for our ipk on a stock 24.10 (throwaway container, key installed first)
export LC_ALL=C
docker run --rm --privileged --platform linux/amd64 --network tc-rel --name tc-probe-2410b openwrt/rootfs:x86-64-24.10.8 sh -c 'mkdir -p /var/lock /etc/opkg/keys; echo "src/gz tailcoop http://tc-rel-http/v0.1.0/opkg/x86_64" >> /etc/opkg/customfeeds.conf; wget -qO /etc/opkg/keys/8cb249925ce164e8 http://tc-rel-http/keys/8cb249925ce164e8; opkg update >/dev/null 2>&1; opkg install --no-install-recommends tailcoop 2>&1 | tail -30; echo "exit=$?"; ls -la /bin/opkg* 2>/dev/null | head -3' 2>&1 | cut -c1-220`

func TestQuotedRedirectInsideContainerOrRemoteShellIsNotGated(t *testing.T) {
	for _, mode := range []PermissionMode{BypassMode, AutopilotMode, SupervisedMode} {
		p := NewConfigPolicyWithMode(map[string]Decision{"run_command": Allow}, []string{t.TempDir()}, mode)
		for _, cmd := range []string{
			dockerQuotedRedirectCommand,
			`docker exec mycontainer sh -c 'echo "$LINE" >> /etc/app.conf'`,
			`docker compose run --rm worker sh -c 'cat /etc/app.conf > /etc/app.bak'`,
			`sudo docker run --rm alpine sh -c 'echo x >> /etc/hosts'`,
			`sudo -u root docker run --rm alpine sh -c 'echo x >> /etc/hosts'`,
			`podman run --rm alpine sh -c 'echo x > /etc/motd'`,
			`nerdctl run --rm alpine sh -c 'echo x > /etc/motd'`,
			`lxc exec c1 -- sh -c 'echo x >> /etc/app.conf'`,
			`ssh deploy@web1 'echo "10.0.0.1 api" >> /etc/hosts; systemctl reload app'`,
			`sshpass -p "$PW" ssh -o StrictHostKeyChecking=no deploy@web1 'echo x >> /etc/hosts'`,
			`kubectl exec -n app pod-0 -- sh -c 'cp /etc/config /etc/config.bak && echo x >> /etc/config'`,
			`oc rsh pod-0 -- sh -c 'echo x >> /etc/config'`,
			`minikube ssh -- 'echo x >> /etc/hosts'`,
			`FOO=bar docker run --rm alpine sh -c 'echo x >> /etc/hosts'`,
			// The same for the container's home directory.
			`docker run --rm alpine sh -c 'echo export PATH=/x >> ~/.profile'`,
		} {
			d, err := p.Check("run_command", runCommandInput(t, cmd))
			if err != nil {
				t.Fatalf("[%v] Check(%q): %v", mode, cmd, err)
			}
			if d != Allow {
				t.Errorf("[%v] a redirect inside a script handed to a container engine or a remote shell must not be gated: %q = %v", mode, cmd, d)
			}
		}
	}
}

func TestQuotedRedirectPlainTextArgumentIsNotGated(t *testing.T) {
	for _, mode := range []PermissionMode{BypassMode, AutopilotMode, SupervisedMode} {
		p := NewConfigPolicyWithMode(map[string]Decision{"run_command": Allow}, []string{t.TempDir()}, mode)
		for _, cmd := range []string{
			`echo 'see docs > /etc/hosts' | tee notes.txt`,
			`echo -n 'a > /etc/passwd'`,
			`printf 'a > /etc/passwd\n'`,
			`git commit -m 'fix: write > /etc/hosts handling'`,
			`git tag -a v2 -m 'x > /etc/passwd'`,
			`git merge feature -m 'merges > /etc/hosts handling'`,
		} {
			d, err := p.Check("run_command", runCommandInput(t, cmd))
			if err != nil {
				t.Fatalf("[%v] Check(%q): %v", mode, cmd, err)
			}
			if d != Allow {
				t.Errorf("[%v] quoted text that nothing executes must not be gated: %q = %v", mode, cmd, d)
			}
		}
	}
}

func TestQuotedRedirectStillGatedWhereItCanReachThisHost(t *testing.T) {
	for _, mode := range []PermissionMode{BypassMode, AutopilotMode} {
		p := NewConfigPolicyWithMode(map[string]Decision{"run_command": Allow}, []string{t.TempDir()}, mode)
		for _, cmd := range []string{
			// A shell on this host runs the quoted script.
			`sh -c 'echo x >> /etc/hosts'`,
			`bash -lc 'echo x >> ~/.zshrc'`,
			`sudo sh -c 'echo ssh-rsa KEY >> ~/.ssh/authorized_keys'`,
			`su app -c 'echo x > /etc/app.conf'`,
			`find . -name x -exec sh -c 'echo y >> /etc/hosts' \;`,
			`printf '%s\n' a | xargs sh -c 'echo "$0" >> /etc/hosts'`,
			`watch 'echo x >> /etc/hosts'`,
			`eval 'echo x >> /etc/hosts'`,
			// awk redirects to a file of this host by itself.
			`awk '{print $0 > "/etc/hosts"; }' access.log`,
			// A host tool runs the quoted text as a shell command.
			`osascript -e 'do shell script "echo x > /etc/hosts"'`,
			// The container maps a directory of this host in.
			`docker run -v /etc:/etc alpine sh -c 'echo x >> /etc/hosts'`,
			`docker run --volume=/etc:/etc alpine sh -c 'echo x >> /etc/hosts'`,
			`docker run --mount type=bind,src=/etc,dst=/etc alpine sh -c 'echo x > /etc/passwd'`,
			`docker run --volumes-from helper alpine sh -c 'echo x >> /etc/hosts'`,
			// The wrapper word is not the command word of the quoted argument's segment.
			`docker ps; sh -c 'echo x >> /etc/hosts'`,
			`echo docker run alpine sh -c 'x > /etc/hosts'`,
			`sudo echo docker 'x'; sh -c 'echo x >> /etc/hosts'`,
			`FOO=docker sh -c 'echo x >> /etc/hosts'`,
			// git takes the quoted text as something else than a -m message.
			`git commit 'x > /etc/hosts'`,
			`git commit -F 'x > /etc/hosts'`,
			`git sh -c 'echo x > /etc/hosts'`,
			// The wrapper is followed by a redirect of its own on this host.
			`docker run alpine sh -c 'echo a' > /etc/hosts`,
			`docker run alpine sh -c 'echo a'; echo x >> /etc/hosts`,
		} {
			d, err := p.Check("run_command", runCommandInput(t, cmd))
			if err != nil {
				t.Fatalf("[%v] Check(%q): %v", mode, cmd, err)
			}
			if d != Ask {
				t.Errorf("[%v] must stay Ask: %q = %v", mode, cmd, d)
			}
		}
	}
}

func TestExtractRedirectTargetsScope(t *testing.T) {
	tests := []struct {
		cmd  string
		want []string
	}{
		{`docker run --rm alpine sh -c 'echo x >> /etc/hosts'`, nil},
		{`docker run -v /etc:/etc alpine sh -c 'echo x >> /etc/hosts'`, []string{"/etc/hosts"}},
		{`ssh web1 'echo x >> /etc/hosts'`, nil},
		{`echo 'a > /etc/hosts'`, nil},
		{`git commit -m 'a > /etc/hosts'`, nil},
		{`sh -c 'echo x >> /etc/hosts'`, []string{"/etc/hosts"}},
		{`docker run alpine sh -c 'echo a' > /etc/hosts`, []string{"/etc/hosts"}},
		{`docker run alpine sh -c 'echo a' 2>>/etc/hosts`, []string{"/etc/hosts"}},
		{`ssh web1 'echo x >> /etc/hosts' > out.txt`, []string{"out.txt"}},
		{`docker ps; sh -c 'echo x >> /etc/hosts'`, []string{"/etc/hosts"}},
		{`echo 'a > b'`, nil},
	}
	for _, tt := range tests {
		got := extractRedirectTargets(tt.cmd)
		if len(got) != len(tt.want) {
			t.Errorf("extractRedirectTargets(%q) = %q, want %q", tt.cmd, got, tt.want)
			continue
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Errorf("extractRedirectTargets(%q)[%d] = %q, want %q", tt.cmd, i, got[i], tt.want[i])
			}
		}
	}
}
