package protocol

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"mytoolcamera/internal/model"
	"mytoolcamera/internal/netutil"
)

const (
	sadpMulticast = "239.255.255.250"
	sadpPort      = 37020
)

var (
	nonHexRe     = regexp.MustCompile(`[^0-9a-fA-F]`)
	sadpProbeRe  = regexp.MustCompile(`(?i)<Probe\b`)
	sadpMatchRe  = regexp.MustCompile(`(?i)<ProbeMatch\b`)
)

// SadpUpdateParams defines parameters for Hikvision SADP UDP IP updates.
type SadpUpdateParams struct {
	UUID       string
	MACHyphen  string
	Password   string
	IP         string
	SubnetMask string
	Gateway    string
	DHCP       bool
	LocalIP    string
}

// FormatMAC normalizes a MAC address to uppercase colon-separated form.
func FormatMAC(mac string) string {
	clean := strings.ToUpper(nonHexRe.ReplaceAllString(mac, ""))
	if len(clean) != 12 {
		return strings.ToUpper(strings.TrimSpace(mac))
	}
	return fmt.Sprintf("%s:%s:%s:%s:%s:%s", clean[0:2], clean[2:4], clean[4:6], clean[6:8], clean[8:10], clean[10:12])
}

// ParseSadpMatch parses a Hikvision SADP ProbeMatch XML response into a Camera struct.
func ParseSadpMatch(xmlStr string) *model.Camera {
	if xmlStr == "" || !strings.Contains(xmlStr, "ProbeMatch") {
		return nil
	}
	ipRaw := ExtractTag(xmlStr, "IPv4Address")
	ip := ""
	if netutil.IsValidIP(ipRaw) {
		ip = ipRaw
	}
	mac := FormatMAC(ExtractTag(xmlStr, "MAC"))
	if ip == "" && mac == "" {
		return nil
	}

	mask := ExtractTag(xmlStr, "IPv4SubnetMask")
	if !netutil.IsValidIP(mask) {
		mask = "255.255.255.0"
	}
	gateway := ExtractTag(xmlStr, "IPv4Gateway")
	if !netutil.IsValidIP(gateway) {
		gateway = ""
	}
	httpPort, _ := strconv.Atoi(ExtractTag(xmlStr, "HttpPort"))
	if httpPort <= 0 {
		httpPort = 80
	}
	cmdPort, _ := strconv.Atoi(ExtractTag(xmlStr, "CommandPort"))
	if cmdPort <= 0 {
		cmdPort = 8000
	}

	camModel := ExtractTag(xmlStr, "DeviceDescription")
	if camModel == "" {
		camModel = ExtractTag(xmlStr, "DeviceType")
	}
	if camModel == "" {
		camModel = "Hikvision Camera"
	}
	serial := ExtractTag(xmlStr, "DeviceSN")
	firmware := ExtractTag(xmlStr, "SoftwareVersion")
	dhcp := strings.EqualFold(ExtractTag(xmlStr, "DHCP"), "true")
	activated := !strings.EqualFold(ExtractTag(xmlStr, "Activated"), "false")

	resolvedIP := ip
	if resolvedIP == "" {
		resolvedIP = "0.0.0.0"
	}
	id := ip
	if id == "" {
		id = mac
	}

	openPorts := []int{httpPort}
	if cmdPort > 0 && cmdPort != httpPort {
		openPorts = append(openPorts, cmdPort)
	}

	return &model.Camera{
		ID:               id,
		IP:               resolvedIP,
		Port:             httpPort,
		HTTPPort:         httpPort,
		CommandPort:      cmdPort,
		XAddr:            fmt.Sprintf("http://%s:%d/onvif/device_service", resolvedIP, httpPort),
		Name:             camModel,
		Model:            camModel,
		Manufacturer:     "HIKVISION",
		Brand:            "Hikvision",
		SerialNumber:     serial,
		FirmwareVersion:  firmware,
		MAC:              mac,
		SubnetMask:       mask,
		PrefixLength:     netutil.MaskToPrefix(mask),
		Gateway:          gateway,
		DHCP:             dhcp,
		Activated:        model.BoolPtr(activated),
		OpenPorts:        openPorts,
		OnvifSupported:   model.BoolPtr(false),
		SadpSupported:    true,
		DetectedProtocol: "hikvision",
		TrackingEnabled:  nil,
		DiscoverySource:  "Hikvision SADP",
	}
}

// SadpDiscovery discovers Hikvision devices over UDP 37020 multicast and broadcast.
func SadpDiscovery(ctx context.Context, localIps []string, timeout time.Duration) []model.Camera {
	if ctx.Err() != nil {
		return nil
	}
	if timeout <= 0 {
		timeout = 2600 * time.Millisecond
	}

	ips := make([]string, 0, len(localIps))
	for _, ip := range localIps {
		if ip != "" && ip != "0.0.0.0" && netutil.IsValidIP(ip) {
			ips = append(ips, ip)
		}
	}
	if len(ips) == 0 {
		ips = []string{"0.0.0.0"}
	}

	uuid := strings.ToUpper(randomUUID())
	probeBytes := []byte(fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?><Probe><Uuid>%s</Uuid><Types>inquiry</Types></Probe>`, uuid))
	mcastAddr := &net.UDPAddr{IP: net.ParseIP(sadpMulticast), Port: sadpPort}
	bcastAddr := &net.UDPAddr{IP: net.IPv4bcast, Port: sadpPort}

	discCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var mu sync.Mutex
	found := make(map[string]model.Camera)
	var wg sync.WaitGroup

	for _, bindIP := range ips {
		wg.Add(1)
		go func(localIP string) {
			defer wg.Done()
			conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(localIP), Port: 0})
			if err != nil {
				return
			}
			defer conn.Close()

			go func() {
				<-discCtx.Done()
				_ = conn.Close()
			}()

			send := func() {
				_, _ = conn.WriteToUDP(probeBytes, mcastAddr)
				_, _ = conn.WriteToUDP(probeBytes, bcastAddr)
			}
			send()
			go func() {
				for _, delay := range []time.Duration{300 * time.Millisecond, 400 * time.Millisecond} {
					select {
					case <-time.After(delay):
						send()
					case <-discCtx.Done():
						return
					}
				}
			}()

			buf := make([]byte, 16384)
			for {
				_ = conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
				n, _, err := conn.ReadFromUDP(buf)
				if err != nil {
					if discCtx.Err() != nil {
						return
					}
					if ne, ok := err.(net.Error); ok && ne.Timeout() {
						continue
					}
					return
				}
				if parsed := ParseSadpMatch(string(buf[:n])); parsed != nil {
					key := parsed.MAC
					if key == "" {
						key = parsed.IP
					}
					mu.Lock()
					found[key] = *parsed
					mu.Unlock()
				}
			}
		}(bindIP)
	}

	wg.Wait()
	out := make([]model.Camera, 0, len(found))
	for _, cam := range found {
		out = append(out, cam)
	}
	return out
}

// BuildSadpUpdateXML builds an XML-escaped Hikvision SADP update packet.
func BuildSadpUpdateXML(p SadpUpdateParams) string {
	mask := p.SubnetMask
	if mask == "" {
		mask = "255.255.255.0"
	}
	dhcpStr := "false"
	if p.DHCP {
		dhcpStr = "true"
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<Probe>
  <Uuid>%s</Uuid>
  <Types>update</Types>
  <PWErrorParse>true</PWErrorParse>
  <MAC>%s</MAC>
  <Password>%s</Password>
  <IPv4Address>%s</IPv4Address>
  <IPv4SubnetMask>%s</IPv4SubnetMask>
  <IPv4Gateway>%s</IPv4Gateway>
  <DHCP>%s</DHCP>
</Probe>`,
		EscapeXML(p.UUID),
		EscapeXML(p.MACHyphen),
		EscapeXML(p.Password),
		EscapeXML(p.IP),
		EscapeXML(mask),
		EscapeXML(p.Gateway),
		dhcpStr,
	)
}

// SadpSetIP updates a Hikvision camera's IP over SADP UDP across LAN interfaces.
func SadpSetIP(ctx context.Context, camera model.Camera, auth *model.Auth, params SadpUpdateParams, timeout time.Duration) (*ProtocolResult, error) {
	if strings.TrimSpace(camera.MAC) == "" {
		return nil, errors.New("Thiếu địa chỉ MAC để đổi IP qua SADP")
	}
	if timeout <= 0 {
		timeout = 3500 * time.Millisecond
	}

	uuid := strings.ToUpper(randomUUID())
	macHyphen := strings.ReplaceAll(strings.ToUpper(camera.MAC), ":", "-")
	password := ""
	if auth != nil {
		password = auth.Password
	}

	params.UUID = uuid
	params.MACHyphen = macHyphen
	params.Password = password
	updateBytes := []byte(BuildSadpUpdateXML(params))

	var targetIfaces []string
	if params.LocalIP != "" && params.LocalIP != "ALL" && netutil.IsValidIP(params.LocalIP) {
		targetIfaces = []string{params.LocalIP}
	} else {
		for _, nic := range netutil.GetLanInterfaces() {
			targetIfaces = append(targetIfaces, nic.Address)
		}
	}
	if len(targetIfaces) == 0 {
		targetIfaces = []string{"0.0.0.0"}
	}

	mcastAddr := &net.UDPAddr{IP: net.ParseIP(sadpMulticast), Port: sadpPort}
	bcastAddr := &net.UDPAddr{IP: net.IPv4bcast, Port: sadpPort}

	opCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type sadpOutcome struct {
		res *ProtocolResult
		err error
	}
	outcomeCh := make(chan sadpOutcome, len(targetIfaces))

	var wg sync.WaitGroup
	for _, bindIP := range targetIfaces {
		wg.Add(1)
		go func(localIP string) {
			defer wg.Done()
			conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(localIP), Port: 0})
			if err != nil {
				return
			}
			defer conn.Close()

			go func() {
				<-opCtx.Done()
				_ = conn.Close()
			}()

			_, _ = conn.WriteToUDP(updateBytes, mcastAddr)
			_, _ = conn.WriteToUDP(updateBytes, bcastAddr)

			buf := make([]byte, 8192)
			for {
				_ = conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
				n, _, err := conn.ReadFromUDP(buf)
				if err != nil {
					if opCtx.Err() != nil {
						return
					}
					if ne, ok := err.(net.Error); ok && ne.Timeout() {
						continue
					}
					return
				}
				xmlStr := string(buf[:n])
				// Ignore echoed <Probe>
				if sadpProbeRe.MatchString(xmlStr) && !sadpMatchRe.MatchString(xmlStr) {
					continue
				}
				if !strings.Contains(xmlStr, uuid) && !strings.Contains(strings.ToUpper(xmlStr), macHyphen) {
					continue
				}
				result := strings.ToLower(ExtractTag(xmlStr, "Result"))
				desc := ExtractTag(xmlStr, "Description")
				if desc == "" {
					desc = ExtractTag(xmlStr, "ErrorCode")
				}
				if result == "success" {
					select {
					case outcomeCh <- sadpOutcome{res: &ProtocolResult{OK: true, Protocol: "Hikvision SADP"}}:
					default:
					}
					cancel()
					return
				}
				if result == "failed" || desc != "" {
					if desc == "" {
						desc = "Sai mật khẩu hoặc không hợp lệ"
					}
					select {
					case outcomeCh <- sadpOutcome{err: fmt.Errorf("SADP từ chối: %s", desc)}:
					default:
					}
					cancel()
					return
				}
			}
		}(bindIP)
	}

	doneCh := make(chan struct{})
	go func() {
		wg.Wait()
		close(doneCh)
	}()

	select {
	case out := <-outcomeCh:
		return out.res, out.err
	case <-doneCh:
		select {
		case out := <-outcomeCh:
			return out.res, out.err
		default:
			return nil, errors.New("SADP không nhận được phản hồi xác nhận từ camera")
		}
	}
}

// BuildSadpActivateXML builds an XML-escaped Hikvision SADP activate packet.
func BuildSadpActivateXML(uuid, macHyphen, password string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<Probe>
  <Uuid>%s</Uuid>
  <Types>activate</Types>
  <MAC>%s</MAC>
  <Password>%s</Password>
</Probe>`, EscapeXML(uuid), EscapeXML(macHyphen), EscapeXML(password))
}

// SadpActivate activates a factory-new Hikvision camera over SADP UDP 37020.
func SadpActivate(ctx context.Context, camera model.Camera, password, localIP string, timeout time.Duration) (*ProtocolResult, error) {
	if strings.TrimSpace(camera.MAC) == "" {
		return nil, errors.New("Thiếu địa chỉ MAC để kích hoạt qua SADP")
	}
	if strings.TrimSpace(password) == "" {
		return nil, errors.New("Vui lòng nhập mật khẩu kích hoạt")
	}
	if timeout <= 0 {
		timeout = 3500 * time.Millisecond
	}

	uuid := strings.ToUpper(randomUUID())
	macHyphen := strings.ReplaceAll(strings.ToUpper(camera.MAC), ":", "-")
	activateBytes := []byte(BuildSadpActivateXML(uuid, macHyphen, password))

	var targetIfaces []string
	if localIP != "" && localIP != "ALL" && netutil.IsValidIP(localIP) {
		targetIfaces = []string{localIP}
	} else {
		for _, nic := range netutil.GetLanInterfaces() {
			targetIfaces = append(targetIfaces, nic.Address)
		}
	}
	if len(targetIfaces) == 0 {
		targetIfaces = []string{"0.0.0.0"}
	}

	mcastAddr := &net.UDPAddr{IP: net.ParseIP(sadpMulticast), Port: sadpPort}
	bcastAddr := &net.UDPAddr{IP: net.IPv4bcast, Port: sadpPort}

	opCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type sadpOutcome struct {
		res *ProtocolResult
		err error
	}
	outcomeCh := make(chan sadpOutcome, len(targetIfaces))

	var wg sync.WaitGroup
	for _, bindIP := range targetIfaces {
		wg.Add(1)
		go func(ifaceIP string) {
			defer wg.Done()
			conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(ifaceIP), Port: 0})
			if err != nil {
				return
			}
			defer conn.Close()

			go func() {
				<-opCtx.Done()
				_ = conn.Close()
			}()

			_, _ = conn.WriteToUDP(activateBytes, mcastAddr)
			_, _ = conn.WriteToUDP(activateBytes, bcastAddr)

			buf := make([]byte, 8192)
			for {
				_ = conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
				n, _, err := conn.ReadFromUDP(buf)
				if err != nil {
					if opCtx.Err() != nil {
						return
					}
					if ne, ok := err.(net.Error); ok && ne.Timeout() {
						continue
					}
					return
				}
				xmlStr := string(buf[:n])
				if sadpProbeRe.MatchString(xmlStr) && !sadpMatchRe.MatchString(xmlStr) {
					continue
				}
				if !strings.Contains(xmlStr, uuid) && !strings.Contains(strings.ToUpper(xmlStr), macHyphen) {
					continue
				}
				result := strings.ToLower(ExtractTag(xmlStr, "Result"))
				desc := ExtractTag(xmlStr, "Description")
				if desc == "" {
					desc = ExtractTag(xmlStr, "ErrorCode")
				}
				if result == "success" {
					select {
					case outcomeCh <- sadpOutcome{res: &ProtocolResult{OK: true, Protocol: "Hikvision SADP"}}:
					default:
					}
					cancel()
					return
				}
				if result == "failed" || desc != "" {
					if desc == "" {
						desc = "Thiết bị đã kích hoạt hoặc mật khẩu không hợp lệ"
					}
					select {
					case outcomeCh <- sadpOutcome{err: fmt.Errorf("SADP từ chối kích hoạt: %s", desc)}:
					default:
					}
					cancel()
					return
				}
			}
		}(bindIP)
	}

	doneCh := make(chan struct{})
	go func() {
		wg.Wait()
		close(doneCh)
	}()

	select {
	case out := <-outcomeCh:
		return out.res, out.err
	case <-doneCh:
		select {
		case out := <-outcomeCh:
			return out.res, out.err
		default:
			return nil, errors.New("SADP không nhận được phản hồi kích hoạt từ camera")
		}
	}
}
