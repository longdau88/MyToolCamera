package netutil

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"mytoolcamera/internal/model"
)

// CameraOUIMap maps common IP camera MAC OUI prefixes to vendor names.
var CameraOUIMap = map[string]string{
	"C0:56:E3": "Hikvision",
	"44:19:B6": "Hikvision",
	"28:57:BE": "Hikvision",
	"BC:AD:28": "Hikvision",
	"54:C4:15": "Hikvision",
	"A4:14:37": "Hikvision",
	"18:68:CB": "Hikvision",
	"C4:2F:90": "Hikvision",
	"E0:BA:AD": "Dahua",
	"3C:EF:8C": "Dahua",
	"90:02:A9": "Dahua",
	"4C:11:BF": "Dahua",
	"A0:BD:1D": "Dahua",
	"14:A7:8B": "Dahua",
	"B4:A3:82": "Dahua",
	"48:EA:63": "Uniview",
	"6C:F1:7E": "Uniview",
	"00:40:8C": "Axis",
	"AC:CC:8E": "Axis",
	"B8:A4:4F": "Axis",
	"00:09:18": "Hanwha/Samsung",
	"00:16:6C": "Hanwha/Samsung",
	"E4:30:22": "Hanwha/Samsung",
	"9C:8E:CD": "Amcrest",
	"EC:71:DB": "Reolink",
	"B0:4E:26": "TP-Link",
	"50:C7:BF": "TP-Link",
	"00:02:D1": "Vivotek",
	"00:0F:7C": "Acti",
	"70:B3:D5": "Tiandy",
}

var (
	virtualIfaceRe = regexp.MustCompile(`(?i)vethernet|vmware|virtualbox|vbox|hyper-v|wsl|docker|tailscale|zerotier|radmin|hamachi|loopback|tap-|tun`)
	arpLineRe      = regexp.MustCompile(`(\d{1,3}(?:\.\d{1,3}){3})\s+.*?\b([0-9a-fA-F]{2}[:-](?:[0-9a-fA-F]{2}[:-]){4}[0-9a-fA-F]{2})\b`)
	digitsOnlyRe   = regexp.MustCompile(`^\d+$`)
)

// ArpEntry stores MAC and detected OUI vendor for an IP.
type ArpEntry struct {
	MAC    string
	Vendor string
}

// IsValidIP checks whether ip is a strict dotted IPv4 address.
func IsValidIP(ip string) bool {
	parts := strings.Split(strings.TrimSpace(ip), ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if !digitsOnlyRe.MatchString(p) {
			return false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 255 {
			return false
		}
	}
	return true
}

// IPToUint32 converts a dotted IPv4 address to uint32.
func IPToUint32(ip string) uint32 {
	parts := strings.Split(strings.TrimSpace(ip), ".")
	if len(parts) != 4 {
		return 0
	}
	var out uint32
	for _, p := range parts {
		n, _ := strconv.Atoi(p)
		out = (out << 8) | uint32(n&0xff)
	}
	return out
}

// Uint32ToIP converts a uint32 to dotted IPv4 format.
func Uint32ToIP(num uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", (num>>24)&0xff, (num>>16)&0xff, (num>>8)&0xff, num&0xff)
}

// MaskToPrefix converts an IPv4 subnet mask into prefix length (0-32).
func MaskToPrefix(mask string) int {
	if !IsValidIP(mask) {
		return 24
	}
	intMask := IPToUint32(mask)
	bits := 0
	for i := 31; i >= 0; i-- {
		if (intMask>>uint(i))&1 == 1 {
			bits++
		} else {
			break
		}
	}
	return bits
}

// PrefixToMask converts a prefix length (0-32) to dotted IPv4 mask.
func PrefixToMask(prefix int) string {
	if prefix < 0 {
		prefix = 0
	}
	if prefix > 32 {
		prefix = 32
	}
	var intMask uint32
	if prefix > 0 {
		intMask = ^uint32(0) << uint(32-prefix)
	}
	return Uint32ToIP(intMask)
}

// ExpandSubnetHosts expands a base IP and prefix length into usable host IPs (capped at /22 and maxHosts).
func ExpandSubnetHosts(ip string, prefix int, maxHosts int) []string {
	if prefix <= 0 || prefix > 32 {
		prefix = 24
	}
	if maxHosts <= 0 {
		maxHosts = 1024
	}
	effectivePrefix := prefix
	if effectivePrefix < 22 {
		effectivePrefix = 22
	}
	ipInt := IPToUint32(ip)
	maskInt := ^uint32(0) << uint(32-effectivePrefix)
	network := ipInt & maskInt
	broadcast := network | ^maskInt

	var hosts []string
	for cur := network + 1; cur < broadcast && len(hosts) < maxHosts; cur++ {
		hosts = append(hosts, Uint32ToIP(cur))
	}
	return hosts
}

// LookupOUIVendor resolves a camera vendor from a MAC address prefix.
func LookupOUIVendor(mac string) string {
	if strings.TrimSpace(mac) == "" {
		return ""
	}
	normalized := strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(mac)), "-", ":")
	if len(normalized) < 8 {
		return ""
	}
	return CameraOUIMap[normalized[:8]]
}

// GetLanInterfaces returns all non-loopback IPv4 interfaces, physical adapters first.
func GetLanInterfaces() []model.LanInterface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return []model.LanInterface{}
	}

	result := make([]model.LanInterface, 0)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ipv4 := ipNet.IP.To4()
			if ipv4 == nil || ipv4.IsLoopback() {
				continue
			}
			addrStr := ipv4.String()
			ones, _ := ipNet.Mask.Size()
			maskStr := PrefixToMask(ones)
			ipInt := IPToUint32(addrStr)
			maskInt := IPToUint32(maskStr)
			netInt := ipInt & maskInt
			subnetCidr := fmt.Sprintf("%s/%d", Uint32ToIP(netInt), ones)
			gatewayGuess := Uint32ToIP(netInt + 1)

			result = append(result, model.LanInterface{
				Name:         iface.Name,
				Address:      addrStr,
				Netmask:      maskStr,
				PrefixLength: ones,
				SubnetCidr:   subnetCidr,
				GatewayGuess: gatewayGuess,
				MAC:          strings.ToUpper(iface.HardwareAddr.String()),
				IsVirtual:    virtualIfaceRe.MatchString(iface.Name),
			})
		}
	}

	sort.SliceStable(result, func(i, j int) bool {
		if result[i].IsVirtual != result[j].IsVirtual {
			return !result[i].IsVirtual
		}
		return result[i].Name < result[j].Name
	})

	return result
}

// ParseArpTable runs `arp -a` and extracts IP -> MAC/Vendor entries.
func ParseArpTable(ctx context.Context) map[string]ArpEntry {
	out := make(map[string]ArpEntry)
	cmdCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	raw, err := exec.CommandContext(cmdCtx, "arp", "-a").Output()
	if err != nil || len(raw) == 0 {
		return out
	}

	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	for _, line := range lines {
		m := arpLineRe.FindStringSubmatch(line)
		if len(m) < 3 {
			continue
		}
		ip := m[1]
		mac := strings.ReplaceAll(strings.ToUpper(m[2]), "-", ":")
		if mac == "FF:FF:FF:FF:FF:FF" || !IsValidIP(ip) {
			continue
		}
		out[ip] = ArpEntry{
			MAC:    mac,
			Vendor: LookupOUIVendor(mac),
		}
	}
	return out
}
