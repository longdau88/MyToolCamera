package protocol

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"mytoolcamera/internal/httpauth"
	"mytoolcamera/internal/model"
	"mytoolcamera/internal/netutil"
)

const (
	wsDiscoveryMulticast = "239.255.255.250"
	wsDiscoveryPort      = 3702
)

var (
	soapEnvelopeRe    = regexp.MustCompile(`(?i)<(?:[\w.-]+:)?Envelope\b`)
	soapFaultRe       = regexp.MustCompile(`(?i)<(?:[\w.-]+:)?Fault\b`)
	devInfoRespRe     = regexp.MustCompile(`(?i)<(?:[\w.-]+:)?GetDeviceInformationResponse\b`)
	netIfacesRespRe   = regexp.MustCompile(`(?i)<(?:[\w.-]+:)?(?:GetNetworkInterfacesResponse|NetworkInterfaces)\b`)
	capsRespRe        = regexp.MustCompile(`(?i)<(?:[\w.-]+:)?(?:GetCapabilitiesResponse|Capabilities)\b`)
	ifaceTokenAttrRe  = regexp.MustCompile(`(?i)<(?:[\w.-]+:)?NetworkInterfaces\b[^>]*token="([^"]+)"`)
	profileTokenAttrRe = regexp.MustCompile(`(?i)<(?:[\w.-]+:)?Profiles\b[^>]*token="([^"]+)"`)
)

// WSDiscoveryItem holds one camera found via ONVIF WS-Discovery.
type WSDiscoveryItem struct {
	IP              string
	Port            int
	XAddr           string
	XAddrs          []string
	Name            string
	Model           string
	Location        string
	MAC             string
	Types           string
	DiscoverySource string
}

// ScopeInfo holds parsed ONVIF scope attributes.
type ScopeInfo struct {
	Name     string
	Hardware string
	Location string
	MAC      string
}

// OnvifDeviceInfo holds fields from GetDeviceInformation.
type OnvifDeviceInfo struct {
	Manufacturer    string
	Model           string
	FirmwareVersion string
	SerialNumber    string
	HardwareID      string
}

// OnvifNetworkInfo holds fields from GetNetworkInterfaces.
type OnvifNetworkInfo struct {
	InterfaceToken string
	HwAddress      string
	Address        string
	PrefixLength   int
	DHCP           bool
}

// OnvifCapabilities holds XAddr endpoints from GetCapabilities.
type OnvifCapabilities struct {
	PTZXAddr       string
	AnalyticsXAddr string
	MediaXAddr     string
}

// SetNetworkParams configures IP, gateway, and DNS for ONVIF SetNetworkInterfaces.
type SetNetworkParams struct {
	InterfaceToken string
	IP             string
	PrefixLength   int
	DHCP           bool
	Gateway        string
	DNS            string
	DNS2           string
}

// ProtocolResult captures outcome metadata from a protocol call.
type ProtocolResult struct {
	OK           bool
	RebootNeeded bool
	Enabled      bool
	Protocol     string
	Warnings     []string
}

// EscapeXML escapes special XML characters safely.
func EscapeXML(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return r.Replace(s)
}

// ExtractTag extracts the first inner text of an XML element (with optional namespace prefix).
func ExtractTag(xmlStr, tagName string) string {
	pattern := fmt.Sprintf(`(?is)<(?:[\w.-]+:)?%s\b[^>]*>(.*?)</(?:[\w.-]+:)?%s>`, regexp.QuoteMeta(tagName), regexp.QuoteMeta(tagName))
	re, err := regexp.Compile(pattern)
	if err != nil {
		return ""
	}
	m := re.FindStringSubmatch(xmlStr)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(m[1])
}

// ExtractAllTags extracts all inner texts matching tagName.
func ExtractAllTags(xmlStr, tagName string) []string {
	pattern := fmt.Sprintf(`(?is)<(?:[\w.-]+:)?%s\b[^>]*>(.*?)</(?:[\w.-]+:)?%s>`, regexp.QuoteMeta(tagName), regexp.QuoteMeta(tagName))
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil
	}
	matches := re.FindAllStringSubmatch(xmlStr, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) >= 2 {
			out = append(out, strings.TrimSpace(m[1]))
		}
	}
	return out
}

func safeDecodeURI(s string) string {
	decoded, err := url.PathUnescape(s)
	if err != nil {
		return s
	}
	return decoded
}

// ParseScopes extracts ONVIF name, hardware, location, and MAC from a Scopes string.
func ParseScopes(scopesStr string) ScopeInfo {
	var info ScopeInfo
	if strings.TrimSpace(scopesStr) == "" {
		return info
	}
	for _, s := range strings.Fields(scopesStr) {
		decoded := safeDecodeURI(s)
		switch {
		case strings.Contains(decoded, "/name/"):
			parts := strings.SplitN(decoded, "/name/", 2)
			if len(parts) == 2 && parts[1] != "" {
				info.Name = parts[1]
			}
		case strings.Contains(decoded, "/hardware/"):
			parts := strings.SplitN(decoded, "/hardware/", 2)
			if len(parts) == 2 && parts[1] != "" {
				info.Hardware = parts[1]
			}
		case strings.Contains(decoded, "/location/"):
			parts := strings.SplitN(decoded, "/location/", 2)
			if len(parts) == 2 && parts[1] != "" {
				info.Location = parts[1]
			}
		case strings.Contains(decoded, "/mac/"):
			parts := strings.SplitN(decoded, "/mac/", 2)
			if len(parts) == 2 && parts[1] != "" {
				info.MAC = parts[1]
			}
		}
	}
	return info
}

func randomUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// WSDiscovery broadcasts ONVIF WS-Discovery probes across local IPv4 interfaces.
func WSDiscovery(ctx context.Context, localIps []string, timeout time.Duration) []WSDiscoveryItem {
	if ctx.Err() != nil {
		return nil
	}
	if timeout <= 0 {
		timeout = 2500 * time.Millisecond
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

	probeXML := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope"
            xmlns:w="http://schemas.xmlsoap.org/ws/2004/08/addressing"
            xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery"
            xmlns:dn="http://www.onvif.org/ver10/network/wsdl">
  <e:Header>
    <w:MessageID>urn:uuid:%s</w:MessageID>
    <w:To e:mustUnderstand="true">urn:schemas-xmlsoap-org:ws:2005:04:discovery</w:To>
    <w:Action a:mustUnderstand="true" xmlns:a="http://schemas.xmlsoap.org/ws/2004/08/addressing">http://schemas.xmlsoap.org/ws/2005/04/discovery/Probe</w:Action>
  </e:Header>
  <e:Body>
    <d:Probe>
      <d:Types>dn:NetworkVideoTransmitter</d:Types>
    </d:Probe>
  </e:Body>
</e:Envelope>`, randomUUID())

	probeBytes := []byte(probeXML)
	dstAddr := &net.UDPAddr{IP: net.ParseIP(wsDiscoveryMulticast), Port: wsDiscoveryPort}

	discCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var mu sync.Mutex
	discovered := make(map[string]WSDiscoveryItem)
	var wg sync.WaitGroup

	for _, bindIP := range ips {
		wg.Add(1)
		go func(localIP string) {
			defer wg.Done()
			laddr := &net.UDPAddr{IP: net.ParseIP(localIP), Port: 0}
			conn, err := net.ListenUDP("udp4", laddr)
			if err != nil {
				return
			}
			defer conn.Close()

			go func() {
				<-discCtx.Done()
				_ = conn.Close()
			}()

			_, _ = conn.WriteToUDP(probeBytes, dstAddr)
			go func() {
				select {
				case <-time.After(300 * time.Millisecond):
					_, _ = conn.WriteToUDP(probeBytes, dstAddr)
				case <-discCtx.Done():
				}
			}()

			buf := make([]byte, 16384)
			for {
				_ = conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
				n, raddr, err := conn.ReadFromUDP(buf)
				if err != nil {
					if discCtx.Err() != nil {
						return
					}
					if ne, ok := err.(net.Error); ok && ne.Timeout() {
						continue
					}
					return
				}

				xmlStr := string(buf[:n])
				xaddrsRaw := ExtractTag(xmlStr, "XAddrs")
				scopesRaw := ExtractTag(xmlStr, "Scopes")
				typesRaw := ExtractTag(xmlStr, "Types")
				if xaddrsRaw == "" && !strings.Contains(typesRaw, "NetworkVideoTransmitter") {
					continue
				}

				xaddrs := strings.Fields(xaddrsRaw)
				primaryXAddr := ""
				for _, u := range xaddrs {
					if strings.HasPrefix(u, "http://") {
						primaryXAddr = u
						break
					}
				}
				if primaryXAddr == "" && len(xaddrs) > 0 {
					primaryXAddr = xaddrs[0]
				}
				if primaryXAddr == "" && raddr != nil {
					primaryXAddr = fmt.Sprintf("http://%s/onvif/device_service", raddr.IP.String())
				}

				hostIP := ""
				if raddr != nil {
					hostIP = raddr.IP.String()
				}
				port := 80
				if parsed, err := url.Parse(primaryXAddr); err == nil {
					if h := parsed.Hostname(); netutil.IsValidIP(h) {
						hostIP = h
					}
					if pStr := parsed.Port(); pStr != "" {
						if p, err := strconv.Atoi(pStr); err == nil && p > 0 {
							port = p
						}
					} else if parsed.Scheme == "https" {
						port = 443
					}
				}
				if !netutil.IsValidIP(hostIP) {
					continue
				}

				scopeInfo := ParseScopes(scopesRaw)
				mu.Lock()
				discovered[hostIP] = WSDiscoveryItem{
					IP:              hostIP,
					Port:            port,
					XAddr:           primaryXAddr,
					XAddrs:          xaddrs,
					Name:            scopeInfo.Name,
					Model:           scopeInfo.Hardware,
					Location:        scopeInfo.Location,
					MAC:             scopeInfo.MAC,
					Types:           typesRaw,
					DiscoverySource: "ONVIF WS-Discovery",
				}
				mu.Unlock()
			}
		}(bindIP)
	}

	wg.Wait()
	out := make([]WSDiscoveryItem, 0, len(discovered))
	for _, item := range discovered {
		out = append(out, item)
	}
	return out
}

func buildWSSecurityHeader(username, password string) string {
	if username == "" {
		return ""
	}
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	created := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")

	h := sha1.New()
	_, _ = h.Write(nonce)
	_, _ = h.Write([]byte(created))
	_, _ = h.Write([]byte(password))
	digest := base64.StdEncoding.EncodeToString(h.Sum(nil))
	nonceB64 := base64.StdEncoding.EncodeToString(nonce)

	return fmt.Sprintf(`<s:Header>
    <Security s:mustUnderstand="1" xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd">
      <UsernameToken>
        <Username>%s</Username>
        <Password Type="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest">%s</Password>
        <Nonce EncodingType="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-soap-message-security-1.0#Base64Binary">%s</Nonce>
        <Created xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd">%s</Created>
      </UsernameToken>
    </Security>
  </s:Header>`, EscapeXML(username), digest, nonceB64, created)
}

// SOAPRequest sends an ONVIF SOAP 1.2 request and validates the SOAP response.
func SOAPRequest(ctx context.Context, targetURL, bodyXML string, auth *model.Auth, timeout time.Duration) (string, error) {
	headerXML := ""
	if auth != nil && auth.Username != "" {
		headerXML = buildWSSecurityHeader(auth.Username, auth.Password)
	}
	envelope := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"
            xmlns:tds="http://www.onvif.org/ver10/device/wsdl"
            xmlns:tt="http://www.onvif.org/ver10/schema"
            xmlns:trt="http://www.onvif.org/ver10/media/wsdl"
            xmlns:tptz="http://www.onvif.org/ver20/ptz/wsdl"
            xmlns:tan="http://www.onvif.org/ver20/analytics/wsdl">
  %s
  <s:Body>
    %s
  </s:Body>
</s:Envelope>`, headerXML, bodyXML)

	res, err := httpauth.Request(ctx, targetURL, httpauth.RequestOptions{
		Method:  "POST",
		Headers: map[string]string{"Content-Type": "application/soap+xml; charset=utf-8"},
		Body:    envelope,
		Auth:    auth,
		Timeout: timeout,
	})
	if err != nil {
		return "", err
	}
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return "", fmt.Errorf("HTTP %d: Sai tài khoản hoặc mật khẩu camera", res.StatusCode)
	}
	if res.StatusCode >= 400 {
		fault := ExtractTag(res.Body, "Text")
		if fault == "" {
			fault = ExtractTag(res.Body, "Reason")
		}
		if fault == "" {
			fault = fmt.Sprintf("HTTP %d", res.StatusCode)
		}
		return "", fmt.Errorf("ONVIF Error: %s", fault)
	}
	if !soapEnvelopeRe.MatchString(res.Body) {
		return "", errors.New("Phản hồi không phải SOAP ONVIF hợp lệ")
	}
	if soapFaultRe.MatchString(res.Body) {
		fault := ExtractTag(res.Body, "Text")
		if fault == "" {
			fault = ExtractTag(res.Body, "Reason")
		}
		if fault == "" {
			fault = "SOAP Fault"
		}
		return "", fmt.Errorf("ONVIF Fault: %s", fault)
	}
	return res.Body, nil
}

// GetDeviceInformation queries ONVIF GetDeviceInformation.
func GetDeviceInformation(ctx context.Context, xaddr string, auth *model.Auth) (*OnvifDeviceInfo, error) {
	xmlStr, err := SOAPRequest(ctx, xaddr, "<tds:GetDeviceInformation/>", auth, 3500*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if !devInfoRespRe.MatchString(xmlStr) {
		return nil, errors.New("Phản hồi GetDeviceInformation không hợp lệ")
	}
	return &OnvifDeviceInfo{
		Manufacturer:    ExtractTag(xmlStr, "Manufacturer"),
		Model:           ExtractTag(xmlStr, "Model"),
		FirmwareVersion: ExtractTag(xmlStr, "FirmwareVersion"),
		SerialNumber:    ExtractTag(xmlStr, "SerialNumber"),
		HardwareID:      ExtractTag(xmlStr, "HardwareId"),
	}, nil
}

// GetNetworkInterfaces queries ONVIF GetNetworkInterfaces.
func GetNetworkInterfaces(ctx context.Context, xaddr string, auth *model.Auth) (*OnvifNetworkInfo, error) {
	xmlStr, err := SOAPRequest(ctx, xaddr, "<tds:GetNetworkInterfaces/>", auth, 3500*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if !netIfacesRespRe.MatchString(xmlStr) {
		return nil, errors.New("Phản hồi GetNetworkInterfaces không hợp lệ")
	}
	ifaceBlock := ExtractTag(xmlStr, "NetworkInterfaces")
	token := "eth0"
	if m := ifaceTokenAttrRe.FindStringSubmatch(xmlStr); len(m) >= 2 {
		token = m[1]
	}
	prefix := 24
	if p, err := strconv.Atoi(ExtractTag(ifaceBlock, "PrefixLength")); err == nil && p > 0 {
		prefix = p
	}
	return &OnvifNetworkInfo{
		InterfaceToken: token,
		HwAddress:      ExtractTag(ifaceBlock, "HwAddress"),
		Address:        ExtractTag(ifaceBlock, "Address"),
		PrefixLength:   prefix,
		DHCP:           strings.EqualFold(ExtractTag(ifaceBlock, "DHCP"), "true"),
	}, nil
}

// GetCapabilities queries ONVIF GetCapabilities.
func GetCapabilities(ctx context.Context, xaddr string, auth *model.Auth) (*OnvifCapabilities, error) {
	xmlStr, err := SOAPRequest(ctx, xaddr, "<tds:GetCapabilities><tds:Category>All</tds:Category></tds:GetCapabilities>", auth, 3500*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if !capsRespRe.MatchString(xmlStr) {
		return nil, errors.New("Phản hồi GetCapabilities không hợp lệ")
	}
	ptzBlock := ExtractTag(xmlStr, "PTZ")
	analyticsBlock := ExtractTag(xmlStr, "Analytics")
	mediaBlock := ExtractTag(xmlStr, "Media")
	return &OnvifCapabilities{
		PTZXAddr:       ExtractTag(ptzBlock, "XAddr"),
		AnalyticsXAddr: ExtractTag(analyticsBlock, "XAddr"),
		MediaXAddr:     ExtractTag(mediaBlock, "XAddr"),
	}, nil
}

// GetProfiles queries ONVIF Media GetProfiles and returns profile tokens.
func GetProfiles(ctx context.Context, mediaXAddr string, auth *model.Auth) ([]string, error) {
	xmlStr, err := SOAPRequest(ctx, mediaXAddr, "<trt:GetProfiles/>", auth, 3500*time.Millisecond)
	if err != nil {
		return nil, err
	}
	matches := profileTokenAttrRe.FindAllStringSubmatch(xmlStr, -1)
	tokens := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) >= 2 {
			tokens = append(tokens, m[1])
		}
	}
	return tokens, nil
}

// SetNetworkDefaultGateway updates only the ONVIF default gateway.
func SetNetworkDefaultGateway(ctx context.Context, xaddr string, auth *model.Auth, gateway string) (*ProtocolResult, error) {
	body := fmt.Sprintf("<tds:SetNetworkDefaultGateway><tt:IPv4Address>%s</tt:IPv4Address></tds:SetNetworkDefaultGateway>", EscapeXML(gateway))
	if _, err := SOAPRequest(ctx, xaddr, body, auth, 5*time.Second); err != nil {
		return nil, err
	}
	return &ProtocolResult{OK: true, Protocol: "ONVIF"}, nil
}

func replaceURLHost(targetURL, newHost string) string {
	parsed, err := url.Parse(targetURL)
	if err != nil {
		return targetURL
	}
	if port := parsed.Port(); port != "" {
		parsed.Host = net.JoinHostPort(newHost, port)
	} else {
		parsed.Host = newHost
	}
	return parsed.String()
}

// SetNetworkInterfaces sets IPv4 address/DHCP, optional gateway, and DNS 1/2 via ONVIF.
func SetNetworkInterfaces(ctx context.Context, xaddr string, auth *model.Auth, params SetNetworkParams) (*ProtocolResult, error) {
	ifaceToken := params.InterfaceToken
	if ifaceToken == "" {
		ifaceToken = "eth0"
	}
	prefix := params.PrefixLength
	if prefix <= 0 || prefix > 32 {
		prefix = 24
	}

	var ipv4Body string
	if params.DHCP {
		ipv4Body = "<tt:DHCP>true</tt:DHCP>"
	} else {
		ipv4Body = fmt.Sprintf(`<tt:Manual>
          <tt:Address>%s</tt:Address>
          <tt:PrefixLength>%d</tt:PrefixLength>
        </tt:Manual>
        <tt:DHCP>false</tt:DHCP>`, EscapeXML(params.IP), prefix)
	}

	body := fmt.Sprintf(`<tds:SetNetworkInterfaces>
    <tds:InterfaceToken>%s</tds:InterfaceToken>
    <tds:NetworkInterface>
      <tt:Enabled>true</tt:Enabled>
      <tt:IPv4>
        <tt:Enabled>true</tt:Enabled>
        %s
      </tt:IPv4>
    </tds:NetworkInterface>
  </tds:SetNetworkInterfaces>`, EscapeXML(ifaceToken), ipv4Body)

	resXML, err := SOAPRequest(ctx, xaddr, body, auth, 6*time.Second)
	if err != nil {
		return nil, err
	}
	rebootNeeded := strings.EqualFold(ExtractTag(resXML, "RebootNeeded"), "true")

	var warnings []string
	candidateXAddrs := []string{xaddr}
	if parsed, err := url.Parse(xaddr); err == nil {
		h := parsed.Hostname()
		isLoopback := h == "127.0.0.1" || h == "localhost"
		if !params.DHCP && netutil.IsValidIP(params.IP) && !isLoopback && h != params.IP {
			candidateXAddrs = append(candidateXAddrs, replaceURLHost(xaddr, params.IP))
		}
	}

	runFollowUp := func(label, soapBody string) {
		var lastErr error
		for _, target := range candidateXAddrs {
			if _, err := SOAPRequest(ctx, target, soapBody, auth, 4*time.Second); err == nil {
				return
			} else {
				lastErr = err
			}
		}
		if lastErr != nil {
			warnings = append(warnings, fmt.Sprintf("%s: %s", label, lastErr.Error()))
		}
	}

	if params.Gateway != "" && !params.DHCP {
		runFollowUp("Gateway", fmt.Sprintf("<tds:SetNetworkDefaultGateway><tt:IPv4Address>%s</tt:IPv4Address></tds:SetNetworkDefaultGateway>", EscapeXML(params.Gateway)))
	}

	var dnsList []string
	if params.DNS != "" && netutil.IsValidIP(params.DNS) {
		dnsList = append(dnsList, params.DNS)
	}
	if params.DNS2 != "" && netutil.IsValidIP(params.DNS2) {
		dnsList = append(dnsList, params.DNS2)
	}
	if len(dnsList) > 0 && !params.DHCP {
		var sb strings.Builder
		sb.WriteString("<tds:SetDNS><tds:FromDHCP>false</tds:FromDHCP>")
		for _, d := range dnsList {
			sb.WriteString(fmt.Sprintf("<tds:DNSManual><tt:Type>IPv4</tt:Type><tt:IPv4Address>%s</tt:IPv4Address></tds:DNSManual>", EscapeXML(d)))
		}
		sb.WriteString("</tds:SetDNS>")
		runFollowUp("DNS", sb.String())
	}

	return &ProtocolResult{
		OK:           true,
		RebootNeeded: rebootNeeded,
		Protocol:     "ONVIF",
		Warnings:     warnings,
	}, nil
}

// SetTrackingOnvif sends an ONVIF PTZ SendAuxiliaryCommand for AutoTrack.
func SetTrackingOnvif(ctx context.Context, camera model.Camera, auth *model.Auth, enabled bool) (*ProtocolResult, error) {
	port := camera.Port
	if port <= 0 {
		port = 80
	}
	ptzURL := camera.PTZXAddr
	if ptzURL == "" {
		ptzURL = fmt.Sprintf("http://%s:%d/onvif/ptz_service", camera.IP, port)
	}
	profileToken := camera.ProfileToken
	if profileToken == "" {
		profileToken = "Profile_1"
	}
	auxData := "tt:AutoTrack|Off"
	if enabled {
		auxData = "tt:AutoTrack|On"
	}

	body := fmt.Sprintf(`<tptz:SendAuxiliaryCommand>
    <tptz:ProfileToken>%s</tptz:ProfileToken>
    <tptz:AuxiliaryData>%s</tptz:AuxiliaryData>
  </tptz:SendAuxiliaryCommand>`, EscapeXML(profileToken), auxData)

	if _, err := SOAPRequest(ctx, ptzURL, body, auth, 5*time.Second); err != nil {
		return nil, err
	}
	return &ProtocolResult{OK: true, Enabled: enabled, Protocol: "ONVIF PTZ Auxiliary"}, nil
}

// SystemReboot triggers an ONVIF device reboot.
func SystemReboot(ctx context.Context, xaddr string, auth *model.Auth) (*ProtocolResult, error) {
	if _, err := SOAPRequest(ctx, xaddr, "<tds:SystemReboot/>", auth, 5*time.Second); err != nil {
		return nil, err
	}
	return &ProtocolResult{OK: true, RebootNeeded: true, Protocol: "ONVIF"}, nil
}

// GetSnapshotURI queries ONVIF Media GetSnapshotUri for a JPEG snapshot URL.
func GetSnapshotURI(ctx context.Context, mediaXAddr, profileToken string, auth *model.Auth) (string, error) {
	if profileToken == "" {
		profileToken = "Profile_1"
	}
	body := fmt.Sprintf(`<trt:GetSnapshotUri><trt:ProfileToken>%s</trt:ProfileToken></trt:GetSnapshotUri>`, EscapeXML(profileToken))
	xmlStr, err := SOAPRequest(ctx, mediaXAddr, body, auth, 4*time.Second)
	if err != nil {
		return "", err
	}
	uri := ExtractTag(xmlStr, "Uri")
	if uri == "" {
		return "", errors.New("ONVIF không trả về Snapshot URI")
	}
	return uri, nil
}

// GetStreamURI queries ONVIF Media GetStreamUri for an RTSP stream URL.
func GetStreamURI(ctx context.Context, mediaXAddr, profileToken string, auth *model.Auth) (string, error) {
	if profileToken == "" {
		profileToken = "Profile_1"
	}
	body := fmt.Sprintf(`<trt:GetStreamUri>
    <trt:StreamSetup>
      <tt:Stream>RTP-Unicast</tt:Stream>
      <tt:Transport><tt:Protocol>RTSP</tt:Protocol></tt:Transport>
    </trt:StreamSetup>
    <trt:ProfileToken>%s</trt:ProfileToken>
  </trt:GetStreamUri>`, EscapeXML(profileToken))
	xmlStr, err := SOAPRequest(ctx, mediaXAddr, body, auth, 4*time.Second)
	if err != nil {
		return "", err
	}
	uri := ExtractTag(xmlStr, "Uri")
	if uri == "" {
		return "", errors.New("ONVIF không trả về Stream URI")
	}
	return uri, nil
}
