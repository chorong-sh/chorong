package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/mailbox"
	"github.com/chorong-sh/chorong/agentbus/internal/registry"
	"github.com/chorong-sh/chorong/pkg/hubcall"
	"github.com/chorong-sh/chorong/pkg/testguard"
)

// SendOnlyService is the State of a refused send, reply, or wake addressed to
// a send-only service. The CLI exits 2 without matching error text.
const SendOnlyService = "send-only"

const serviceProbeTimeout = 2 * time.Second

func configureServices(reg *registry.Registry, box *mailbox.Mailbox, cfg Config) {
	applyServicesConfig(reg, box, cfg.Services, cfg.Machine, cfg.ServiceUnitLiveness, cfg.ServiceCgroup, cfg.ServicePeerUID)
}

func (s *server) applyServices(services []config.ServiceConfig) {
	applyServicesConfig(s.reg, s.box, services, s.serviceMachine, s.serviceUnitLiveness, s.serviceCgroup, s.servicePeerUID)
}

func applyServicesConfig(
	reg *registry.Registry,
	box *mailbox.Mailbox,
	services []config.ServiceConfig,
	machineName string,
	unitLiveness func(ctx context.Context, unit string) string,
	cgroupFn func(pid int) (string, error),
	peerUIDFn func(pid int) (uid int, ok bool),
) {
	machine := cmp.Or(machineName, hubcall.LocalMachine)
	probe := unitLiveness
	if probe == nil {
		probe = probeSystemdUnit
	}
	if len(services) == 0 {
		reg.SetServices(nil, machine, probe)
		box.SetServiceResolver(nil)
		return
	}
	svcs := make([]registry.Service, len(services))
	for i, s := range services {
		svcs[i] = registry.Service{
			Name:  s.Name,
			Units: s.Units,
			When:  s.When,
		}
	}
	reg.SetServices(svcs, machine, probe)

	readCgroup := cgroupFn
	if readCgroup == nil {
		readCgroup = readProcCgroup
	}
	daemonUID := os.Getuid()
	box.SetServiceResolver(func(_ context.Context, peer mailbox.Peer) (mailbox.ServiceIdentity, bool) {
		if peer.PID <= 0 {
			return mailbox.ServiceIdentity{}, false
		}
		uid, hasUID := peer.UID, peer.HasUID
		if peerUIDFn != nil {
			uid, hasUID = peerUIDFn(peer.PID)
		}
		if !hasUID || uid != daemonUID {
			return mailbox.ServiceIdentity{}, false
		}
		cgroup, err := readCgroup(peer.PID)
		if err != nil {
			return mailbox.ServiceIdentity{}, false
		}
		unit, ok := parseCgroupUserUnit(cgroup, daemonUID)
		if !ok {
			return mailbox.ServiceIdentity{}, false
		}
		name, handle, ok := reg.ServiceForUnit(unit)
		if !ok {
			return mailbox.ServiceIdentity{}, false
		}
		return mailbox.ServiceIdentity{Name: name, Handle: handle}, true
	})
}

// parseCgroupUserUnit extracts the systemd user .service unit from the contents
// of /proc/<pid>/cgroup for uid: the .service component under
// user@<uid>.service. Unified cgroup v2 ("0::/...") is preferred over cgroup v1
// ("...:name=systemd:/...").
func parseCgroupUserUnit(cgroup string, uid int) (string, bool) {
	var v2Path, v1Path string
	for _, line := range strings.Split(cgroup, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		controllers, path := parts[1], parts[2]
		if controllers == "" {
			v2Path = path
			continue
		}
		for _, ctrl := range strings.Split(controllers, ",") {
			if ctrl == "name=systemd" {
				v1Path = path
				break
			}
		}
	}
	if v2Path != "" {
		if unit, ok := userUnitFromCgroupPath(v2Path, uid); ok {
			return unit, true
		}
	}
	if v1Path != "" {
		return userUnitFromCgroupPath(v1Path, uid)
	}
	return "", false
}

func userUnitFromCgroupPath(path string, uid int) (string, bool) {
	wantUser := fmt.Sprintf("user@%d.service", uid)
	segments := strings.Split(path, "/")
	underUser := false
	for _, seg := range segments {
		if seg == "" {
			continue
		}
		if !underUser {
			if seg == wantUser {
				underUser = true
			}
			continue
		}
		if strings.HasSuffix(seg, ".service") && len(seg) > len(".service") {
			return seg, true
		}
	}
	return "", false
}

func readProcCgroup(pid int) (string, error) {
	if runtime.GOOS != "linux" {
		return "", errors.New("service callers: Linux only")
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		return "", fmt.Errorf("read cgroup: %w", err)
	}
	return string(data), nil
}

func probeSystemdUnit(ctx context.Context, unit string) string {
	testguard.ForbidInTest("systemctl --user show "+unit, "inject Config.ServiceLiveness in tests")
	if runtime.GOOS != "linux" || unit == "" {
		return "unreachable"
	}
	ctx, cancel := context.WithTimeout(ctx, serviceProbeTimeout)
	defer cancel()
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "show", "-p", "ActiveState", "--value", "--", unit).Output() //nolint:gosec // G204: systemctl queries the configured systemd user unit
	if err != nil {
		return "unreachable"
	}
	return systemdActiveStateToLiveness(string(out))
}

func systemdActiveStateToLiveness(state string) string {
	switch strings.TrimSpace(state) {
	case "active", "reloading", "activating":
		return "alive"
	case "inactive", "deactivating", "failed", "maintenance":
		return "gone"
	default:
		return "unreachable"
	}
}
