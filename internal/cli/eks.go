// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/eksauth"
	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/logx"
)

// EnvExecLog names a file that also receives the stderr output of `dkctl
// eks token`. `dkctl tui` sets it so that exec plugin errors do not
// overwrite the k9s screen: while a full-screen program drives the
// terminal (see eksauth.ScreenOwnsTerminal) the plugin writes to this file
// only; otherwise (kubectl edit/exec or a shell plugin started from k9s,
// which inherit the variable) it writes to stderr as well, so its errors
// still reach the user (spec 6.1.4: errors go to stderr).
const EnvExecLog = "DKCTL_EXEC_LOG"

// execLogScreen reports whether w is the terminal of a full-screen program
// (replaceable in tests).
var execLogScreen = func(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && eksauth.ScreenOwnsTerminal(f)
}

// eksRegionRE is the catalog's region rule (internal/catalog regionRE).
var eksRegionRE = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)

func init() { register(newEKSCmd) }

func newEKSCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "eks",
		Short: "EKS 인증",
	}
	cmd.AddCommand(newEKSTokenCmd(app))
	return cmd
}

// newEKSTokenCmd is the kubeconfig exec credential plugin. Its arguments
// are spec 6.1.3's (--cluster-name, --region, --profile): everything it
// needs to issue a token is there, so it stays fast and reads no dkctl
// configuration on that path. stdout carries exactly one ExecCredential
// JSON document; prompts, hints and logs go to stderr (and $DKCTL_EXEC_LOG).
//
// Only when an error message needs the `dkctl login <cluster>` hint does it
// look the cluster up in the synced catalog. --dkctl-cluster and
// --dkctl-rw are hidden, hint-only flags that a development build wrote
// into kubeconfigs; they are still accepted so that such a kubeconfig
// keeps working until the next `dkctl config apply`.
func newEKSTokenCmd(app *App) *cobra.Command {
	var req eksauth.Request
	cmd := &cobra.Command{
		Use:   "token --cluster-name N --region R --profile P",
		Short: "kubeconfig exec credential 플러그인: EKS 토큰을 발급합니다",
		Long: `kubeconfig exec credential 플러그인입니다. 사람이 직접 호출할 일은 없습니다.
stdout에는 ExecCredential JSON 하나만 출력하고, 프롬프트와 안내는 stderr로 보냅니다.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var logw *execLog
			if path := os.Getenv(EnvExecLog); path != "" {
				lw, err := openExecLog(path)
				if err != nil {
					logx.Debug("exec log unavailable", "path", path, "err", err)
				} else {
					logw = lw
					defer lw.Close()
				}
			}
			stderr := app.ErrOut
			screen := false
			if logw != nil {
				// Under the k9s screen: the log only. Otherwise both, so
				// the user still sees the error on stderr.
				if screen = execLogScreen(app.ErrOut); screen {
					stderr = logw
				} else {
					stderr = io.MultiWriter(app.ErrOut, logw)
				}
				logx.SetOutput(stderr)
				defer logx.SetOutput(app.ErrOut)
			}
			err := runEKSToken(app, stderr, &req)
			if err == nil {
				return nil
			}
			if logw != nil {
				fmt.Fprintf(logw, "오류: %v (eks token --cluster-name %s --profile %s)\n", err, req.EKSName, req.Profile)
			}
			if screen {
				return Exit(1, nil)
			}
			return Exit(1, err)
		},
	}
	f := cmd.Flags()
	f.StringVar(&req.EKSName, "cluster-name", "", "EKS 클러스터 이름 (x-k8s-aws-id)")
	f.StringVar(&req.Region, "region", "", "AWS 리전")
	f.StringVar(&req.Profile, "profile", "", "AWS 프로필")
	for _, n := range []string{"cluster-name", "region", "profile"} {
		_ = cmd.MarkFlagRequired(n)
	}
	f.StringVar(&req.Cluster, "dkctl-cluster", "", "안내 메시지에 쓸 dkctl 클러스터 이름")
	f.BoolVar(&req.RW, "dkctl-rw", false, "안내 메시지에 --rw를 붙임")
	_ = f.MarkHidden("dkctl-cluster")
	_ = f.MarkHidden("dkctl-rw")
	return cmd
}

// runEKSToken validates the arguments, issues the token and writes the
// ExecCredential to stdout.
func runEKSToken(app *App, stderr io.Writer, req *eksauth.Request) error {
	req.EKSName = strings.TrimSpace(req.EKSName)
	req.Region = strings.TrimSpace(req.Region)
	req.Profile = strings.TrimSpace(req.Profile)
	req.Cluster = strings.TrimSpace(req.Cluster)
	if req.EKSName == "" || req.Region == "" || req.Profile == "" {
		return errors.New("--cluster-name/--region/--profile 값이 비어 있습니다")
	}
	if !eksRegionRE.MatchString(req.Region) {
		return fmt.Errorf("--region 값이 올바르지 않습니다: %q", req.Region)
	}
	p, err := app.Paths()
	if err != nil {
		return err
	}
	info, err := eksauth.ParseExecInfo(os.Getenv(eksauth.EnvExecInfo))
	if err != nil {
		return err
	}
	iss := &eksauth.Issuer{Paths: p, ExecInfo: info, Stdin: app.In, Stderr: stderr, ClusterHint: catalogClusterHint(p)}
	tok, err := iss.Token(context.Background(), *req)
	if err != nil {
		return err
	}
	logx.Debug("exec credential", "token", eksauth.TokenFingerprint(tok.Value), "cached", tok.FromCache)
	return eksauth.WriteExecCredential(app.Out, info.APIVersion, tok.Value, tok.Expiration)
}

// catalogClusterHint finds the dkctl cluster of an exec plugin request in
// the synced catalog (with the user's profile overrides): the cluster with
// the request's EKS name and region whose ro or rw profile is the
// request's profile. The issuer calls it only to complete the `dkctl login
// <cluster>` hint of an error message, so the token path reads no dkctl
// configuration. Without a synced standard or a match, ok is false and the
// spec's literal "<cluster>" stays.
func catalogClusterHint(p home.Paths) func(eksauth.Request) (string, bool, bool) {
	return func(r eksauth.Request) (string, bool, bool) {
		ld, uc, err := loadStandard(p)
		if err != nil {
			logx.Debug("login hint: no synced catalog", "err", err)
			return "", false, false
		}
		for _, c := range ld.Catalog.Clusters {
			if c.EKSName != r.EKSName || c.Region != r.Region {
				continue
			}
			rp, err := resolvedProfiles(uc, c)
			if err != nil {
				continue
			}
			switch r.Profile {
			case rp.RO:
				return c.Name, false, true
			case rp.RW:
				return c.Name, true, true
			}
		}
		return "", false, false
	}
}

// execLog appends timestamped lines ("<RFC3339> <text>") to the exec log
// file. Each complete line is written with one write call, so concurrent
// plugin processes do not interleave within a line.
type execLog struct {
	mu  sync.Mutex
	f   *os.File
	buf bytes.Buffer
	now func() time.Time
}

// openExecLog opens path for appending (0600, parent directory 0700). It
// never follows a symlink at path: dkctl writes only inside its home, and
// a link there could make it append to any file of the user.
func openExecLog(path string) (*execLog, error) {
	if err := fsutil.EnsureDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	f, err := openAppendRegular(path)
	if err != nil {
		return nil, err
	}
	return &execLog{f: f, now: time.Now}, nil
}

// openAppendRegular opens path for appending: a new file is created
// exclusively (O_EXCL does not follow a symlink); an existing one must be
// a regular file, and the opened file must be the one checked (a symlink
// swapped in between is refused before anything is written).
func openAppendRegular(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, home.FilePerm) //nolint:gosec // G304: path set by dkctl tui
	if err == nil || !errors.Is(err, fs.ErrExist) {
		return f, err
	}
	before, err := os.Lstat(path) //nolint:gosec // G703: path set by dkctl tui
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("일반 파일이 아니라 열지 않았습니다: %s", path)
	}
	f, err = os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0) //nolint:gosec // G304: path set by dkctl tui
	if err != nil {
		return nil, err
	}
	if after, err := f.Stat(); err != nil || !os.SameFile(before, after) {
		_ = f.Close()
		return nil, fmt.Errorf("파일이 열기 전에 바뀌어 열지 않았습니다: %s", path)
	}
	return f, nil
}

func (l *execLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf.Write(p)
	for {
		line, err := l.buf.ReadBytes('\n')
		if err != nil {
			// Incomplete line: keep it for the next write.
			l.buf.Reset()
			l.buf.Write(line)
			return len(p), nil
		}
		if werr := l.writeLine(line); werr != nil {
			return len(p), werr
		}
	}
}

func (l *execLog) writeLine(line []byte) error {
	out := append([]byte(l.now().Format(time.RFC3339)+" "), line...)
	_, err := l.f.Write(out)
	return err
}

// Close writes a pending incomplete line (e.g. a prompt) and closes the
// file.
func (l *execLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buf.Len() > 0 {
		_ = l.writeLine(append(l.buf.Bytes(), '\n'))
		l.buf.Reset()
	}
	return l.f.Close()
}
