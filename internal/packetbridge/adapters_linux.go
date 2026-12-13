//go:build linux

package packetbridge

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/lemon-casino/UNR/internal/networkmsg"
)

func isLinuxPhysicalNIC(ifName string) bool {
	if ifName == "" || ifName == "lo" {
		return false
	}
	for _, prefix := range []string{"docker", "veth", "br-", "virbr", "tun", "tap", "wg", "tailscale", "zt"} {
		if strings.HasPrefix(ifName, prefix) {
			return false
		}
	}
	_, err := os.Stat(filepath.Join("/sys/class/net", ifName, "device"))
	return err == nil
}

func isLinuxWirelessNIC(ifName string) bool {
	for _, sub := range []string{"wireless", "phy80211"} {
		if _, err := os.Stat(filepath.Join("/sys/class/net", ifName, sub)); err == nil {
			return true
		}
	}
	return false
}

func readLinuxNICSpeed(ifName string) string {
	b, err := os.ReadFile(filepath.Join("/sys/class/net", ifName, "speed"))
	if err != nil {
		return ""
	}
	mbps, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || mbps <= 0 {
		return ""
	}
	if mbps >= 1000 && mbps%1000 == 0 {
		return fmt.Sprintf("%d Gbps", mbps/1000)
	}
	if mbps >= 1000 {
		return fmt.Sprintf("%.1f Gbps", float64(mbps)/1000.0)
	}
	return fmt.Sprintf("%d Mbps", mbps)
}

func readLinuxNICDescription(ifName string, wireless bool) string {
	drvLink, err := os.Readlink(filepath.Join("/sys/class/net", ifName, "device", "driver"))
	drv := ""
	if err == nil && drvLink != "" {
		drv = filepath.Base(drvLink)
	}
	kind := "Ethernet"
	if wireless {
		kind = "Wi-Fi"
	}
	if drv != "" {
		return fmt.Sprintf("Linux %s (%s)", kind, drv)
	}
	return "Linux " + kind
}

// ListAdapters enumerates physical Ethernet and Wi-Fi network adapters via /sys/class/net.
func ListAdapters(ctx context.Context) ([]Adapter, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make([]Adapter, 0, len(ifaces))
	for _, iface := range ifaces {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if iface.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 || len(iface.HardwareAddr) != 6 {
			continue
		}
		if !isLinuxPhysicalNIC(iface.Name) {
			continue
		}
		wireless := isLinuxWirelessNIC(iface.Name)
		status := "Disconnected"
		operBytes, oerr := os.ReadFile(filepath.Join("/sys/class/net", iface.Name, "operstate"))
		if (oerr == nil && strings.EqualFold(strings.TrimSpace(string(operBytes)), "up")) ||
			(oerr != nil && iface.Flags&net.FlagUp != 0) {
			status = "Up"
		}
		out = append(out, Adapter{
			Index:       iface.Index,
			GUID:        iface.Name,
			Name:        iface.Name,
			Description: readLinuxNICDescription(iface.Name, wireless),
			Status:      status,
			Speed:       readLinuxNICSpeed(iface.Name),
			Wireless:    wireless,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out, ctx.Err()
}

func adapterIsWireless(index int) (bool, error) {
	iface, err := net.InterfaceByIndex(index)
	if err != nil {
		return false, networkmsg.Error("adapter_missing", err)
	}
	return isLinuxWirelessNIC(iface.Name), nil
}

func resolveInterface(guid string, index int) (*adapterInterface, error) {
	var iface *net.Interface
	var err error
	name := strings.TrimSpace(guid)
	if name != "" {
		iface, err = net.InterfaceByName(name)
	}
	if (iface == nil || err != nil) && index > 0 {
		iface, err = net.InterfaceByIndex(index)
	}
	if err != nil || iface == nil || len(iface.HardwareAddr) != 6 {
		return nil, networkmsg.Error("adapter_missing", err)
	}
	return &adapterInterface{
		Interface:   iface,
		captureGUID: iface.Name,
	}, nil
}
