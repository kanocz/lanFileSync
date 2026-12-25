package netcond

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

var warnSSID sync.Once

// ssid asks the kernel for the connected network over nl80211, as `iw`
// does. It needs no privileges and no program.
func ssid() string {
	name, err := kernelSSID()
	// ENOENT: this kernel has no Wi-Fi support at all, as on many servers.
	if err != nil && !errors.Is(err, unix.ENOENT) {
		warnSSID.Do(func() { slog.Warn("cannot read the Wi-Fi name; wifi rules will not match", "err", err) })
	}
	return name
}

func kernelSSID() (string, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_GENERIC)
	if err != nil {
		return "", os.NewSyscallError("netlink socket", err)
	}
	defer unix.Close(fd)
	// The kernel answers at once; the limit is for the case it does not.
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 2}); err != nil {
		return "", err
	}

	// nl80211 has no fixed number; the kernel's index of families knows it.
	name := unix.NL80211_GENL_NAME + "\x00"
	req := binary.NativeEndian.AppendUint16(nil, uint16(4+len(name)))
	req = binary.NativeEndian.AppendUint16(req, unix.CTRL_ATTR_FAMILY_NAME)
	replies, err := genl(fd, unix.GENL_ID_CTRL, unix.CTRL_CMD_GETFAMILY, unix.NLM_F_ACK, append(req, name...))
	if err != nil {
		return "", fmt.Errorf("nl80211: %w", err)
	}
	var id []byte
	for _, r := range replies {
		id = nlAttrs(r)[unix.CTRL_ATTR_FAMILY_ID]
	}
	if len(id) != 2 {
		return "", errors.New("nl80211: the kernel sent no family id")
	}

	replies, err = genl(fd, binary.NativeEndian.Uint16(id), unix.NL80211_CMD_GET_INTERFACE, unix.NLM_F_DUMP, nil)
	if err != nil {
		return "", fmt.Errorf("nl80211 interfaces: %w", err)
	}
	// ponytail: with two adapters on two networks only the first one counts.
	// A list of names in Snapshot would lift that.
	for _, r := range replies {
		if s := stationSSID(r, running); s != "" {
			return s, nil
		}
	}
	return "", nil
}

// running reports whether the kernel considers the interface ready to
// carry traffic. On Wi-Fi that is after the password was accepted.
func running(index int) bool {
	i, err := net.InterfaceByIndex(index)
	return err == nil && i.Flags&net.FlagRunning != 0
}

// genl sends one generic netlink request and returns the attributes of
// each reply. flags must ask for an ending: NLM_F_ACK or NLM_F_DUMP.
func genl(fd int, family uint16, cmd uint8, flags uint16, attrs []byte) ([][]byte, error) {
	const header = unix.NLMSG_HDRLEN + unix.GENL_HDRLEN
	msg := binary.NativeEndian.AppendUint32(nil, uint32(header+len(attrs)))
	msg = binary.NativeEndian.AppendUint16(msg, family)
	msg = binary.NativeEndian.AppendUint16(msg, unix.NLM_F_REQUEST|flags)
	msg = append(msg, make([]byte, 8)...) // sequence number and sender: one request at a time needs neither
	msg = append(msg, cmd, 0, 0, 0)
	msg = append(msg, attrs...)
	if err := unix.Sendto(fd, msg, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return nil, os.NewSyscallError("send", err)
	}

	var out [][]byte
	buf := make([]byte, 64<<10)
	for {
		n, err := unix.Read(fd, buf)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, os.NewSyscallError("receive", err)
		}
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			switch m.Header.Type {
			case unix.NLMSG_DONE:
				return out, nil
			case unix.NLMSG_ERROR: // with code 0 it is the acknowledgement
				if len(m.Data) < 4 {
					return nil, unix.EINVAL
				}
				if code := int32(binary.NativeEndian.Uint32(m.Data)); code != 0 {
					return nil, unix.Errno(-code)
				}
				return out, nil
			}
			if len(m.Data) >= unix.GENL_HDRLEN {
				out = append(out, append([]byte(nil), m.Data[unix.GENL_HDRLEN:]...))
			}
		}
	}
}
