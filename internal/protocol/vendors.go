package protocol

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"mytoolcamera/internal/httpauth"
	"mytoolcamera/internal/model"
	"mytoolcamera/internal/netutil"
)

var (
	dahuaOKRe              = regexp.MustCompile(`(?i)^\s*OK(?:\s|$)`)
	hikDeviceInfoRecogRe   = regexp.MustCompile(`(?i)<(?:[\w.-]+:)?(?:DeviceInfo|model|firmwareVersion|serialNumber)\b`)
	hikNetworkIfaceRe      = regexp.MustCompile(`(?i)<(?:[\w.-]+:)?NetworkInterface\b`)
	hikDefaultGatewayRe    = regexp.MustCompile(`(?i)<(?:[\w.-]+:)?DefaultGateway\b`)
	hikCloseIPAddrRe       = regexp.MustCompile(`(?i)</(?:[\w.-]+:)?IPAddress>`)
	hikEnabledTagRe        = regexp.MustCompile(`(?i)<(?:[\w.-]+:)?enabled\b`)
	hikUserBlockRe         = regexp.MustCompile(`(?is)<(?:[\w.-]+:)?User\b[^>]*>.*?</(?:[\w.-]+:)?User>`)
	hikStreamingChanRe     = regexp.MustCompile(`(?i)<(?:[\w.-]+:)?StreamingChannel\b`)
	hikMotionDetectRe      = regexp.MustCompile(`(?i)<(?:[\w.-]+:)?MotionDetection\b`)
	hikVideoOverlayRe      = regexp.MustCompile(`(?i)<(?:[\w.-]+:)?VideoOverlay\b`)
	dahuaEnableTrueRe      = regexp.MustCompile(`(?i)=\s*true\s*$`)
)

// TrackingStatusResult describes the live object tracking capability and state.
type TrackingStatusResult struct {
	Supported  bool
	Enabled    bool
	State      string
	Reason     string
	Protocol   string
	DeviceInfo *model.DeviceInfo
}

// DetectBrand infers vendor protocol family from camera metadata.
func DetectBrand(camera model.Camera) string {
	text := strings.ToLower(fmt.Sprintf("%s %s %s %s", camera.Brand, camera.Manufacturer, camera.Model, camera.ServerHeader))
	if strings.Contains(text, "hikvision") || strings.Contains(text, "ezviz") || strings.Contains(text, "hilook") {
		return "hikvision"
	}
	if strings.Contains(text, "dahua") || strings.Contains(text, "kbvision") || strings.Contains(text, "imou") || strings.Contains(text, "amcrest") {
		return "dahua"
	}
	if strings.Contains(text, "uniview") || strings.Contains(text, "unv") {
		return "uniview"
	}
	return "onvif"
}

// BaseHTTPURL constructs the base HTTP URL for a camera.
func BaseHTTPURL(camera model.Camera) string {
	port := camera.HTTPPort
	if port <= 0 {
		port = camera.Port
	}
	if port <= 0 {
		port = 80
	}
	return fmt.Sprintf("http://%s:%d", camera.IP, port)
}

// IsDahuaOK checks whether a Dahua CGI response indicates OK without false-positives.
func IsDahuaOK(body string) bool {
	return dahuaOKRe.MatchString(body)
}

// BuildDahuaQuery builds a query string keeping literal `[0]` brackets in keys while escaping values.
func BuildDahuaQuery(pairs [][2]string) string {
	parts := make([]string, 0, len(pairs))
	for _, kv := range pairs {
		// Encode spaces as %20 (not +) for strict Dahua CGI compatibility
		escapedVal := strings.ReplaceAll(url.QueryEscape(kv[1]), "+", "%20")
		parts = append(parts, kv[0]+"="+escapedVal)
	}
	return strings.Join(parts, "&")
}

// BuildDahuaQueryMap builds a deterministic Dahua CGI query string from a map.
func BuildDahuaQueryMap(pairs map[string]string) string {
	keys := make([]string, 0, len(pairs))
	for k := range pairs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	ordered := make([][2]string, 0, len(keys))
	for _, k := range keys {
		ordered = append(ordered, [2]string{k, pairs[k]})
	}
	return BuildDahuaQuery(ordered)
}

func patchXMLTag(xmlStr, tagName, rawValue string) string {
	pattern := fmt.Sprintf(`(?is)(<(?:[\w.-]+:)?%s\b[^>]*>).*?(</(?:[\w.-]+:)?%s>)`, regexp.QuoteMeta(tagName), regexp.QuoteMeta(tagName))
	re, err := regexp.Compile(pattern)
	if err != nil {
		return xmlStr
	}
	escaped := EscapeXML(rawValue)
	return re.ReplaceAllString(xmlStr, "${1}"+strings.ReplaceAll(escaped, "$", "$$")+"${2}")
}

func patchXMLBlockTag(xmlStr, parentTag, childTag, rawValue string) string {
	pattern := fmt.Sprintf(`(?is)(<(?:[\w.-]+:)?%s\b[^>]*>)(.*?)(</(?:[\w.-]+:)?%s>)`, regexp.QuoteMeta(parentTag), regexp.QuoteMeta(parentTag))
	re, err := regexp.Compile(pattern)
	if err != nil {
		return xmlStr
	}
	return re.ReplaceAllStringFunc(xmlStr, func(block string) string {
		m := re.FindStringSubmatch(block)
		if len(m) < 4 {
			return block
		}
		return m[1] + patchXMLTag(m[2], childTag, rawValue) + m[3]
	})
}

func clampChannel(ch int) int {
	if ch < 1 {
		return 1
	}
	if ch > 255 {
		return 255
	}
	return ch
}

// HikvisionSetIP updates IP/DHCP/Gateway/DNS on a Hikvision camera via ISAPI.
func HikvisionSetIP(ctx context.Context, camera model.Camera, auth *model.Auth, params SetNetworkParams) (*ProtocolResult, error) {
	prefix := params.PrefixLength
	if prefix <= 0 || prefix > 32 {
		prefix = 24
	}
	subnetMask := netutil.PrefixToMask(prefix)
	addressingType := "static"
	if params.DHCP {
		addressingType = "dynamic"
	}

	var staticBlock string
	if !params.DHCP {
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("<ipAddress>%s</ipAddress>\n    <subnetMask>%s</subnetMask>", EscapeXML(params.IP), EscapeXML(subnetMask)))
		if params.Gateway != "" {
			sb.WriteString(fmt.Sprintf("\n    <DefaultGateway><ipAddress>%s</ipAddress></DefaultGateway>", EscapeXML(params.Gateway)))
		}
		if params.DNS != "" && netutil.IsValidIP(params.DNS) {
			sb.WriteString(fmt.Sprintf("\n    <PrimaryDNS><ipAddress>%s</ipAddress></PrimaryDNS>", EscapeXML(params.DNS)))
		}
		if params.DNS2 != "" && netutil.IsValidIP(params.DNS2) {
			sb.WriteString(fmt.Sprintf("\n    <SecondaryDNS><ipAddress>%s</ipAddress></SecondaryDNS>", EscapeXML(params.DNS2)))
		}
		staticBlock = sb.String()
	}

	xmlStr := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<NetworkInterface version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema">
  <id>1</id>
  <IPAddress version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema">
    <ipVersion>v4</ipVersion>
    <addressingType>%s</addressingType>
    %s
  </IPAddress>
</NetworkInterface>`, addressingType, staticBlock)

	res, err := httpauth.Request(ctx, BaseHTTPURL(camera)+"/ISAPI/System/Network/interfaces/1", httpauth.RequestOptions{
		Method:  "PUT",
		Headers: map[string]string{"Content-Type": "application/xml"},
		Body:    xmlStr,
		Auth:    auth,
		Timeout: 6 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return nil, fmt.Errorf("HTTP %d: Sai tài khoản/mật khẩu Hikvision", res.StatusCode)
	}
	if res.StatusCode >= 400 {
		return nil, fmt.Errorf("Hikvision ISAPI HTTP %d", res.StatusCode)
	}
	return &ProtocolResult{OK: true, Protocol: "Hikvision ISAPI"}, nil
}

// HikvisionSetGatewayOnly updates only DefaultGateway via GET-patch-PUT (preserving IP/mask/DNS).
func HikvisionSetGatewayOnly(ctx context.Context, camera model.Camera, auth *model.Auth, gateway string) (*ProtocolResult, error) {
	targetURL := BaseHTTPURL(camera) + "/ISAPI/System/Network/interfaces/1"
	body := ""

	getRes, err := httpauth.Request(ctx, targetURL, httpauth.RequestOptions{
		Method:  "GET",
		Auth:    auth,
		Timeout: 4 * time.Second,
	})
	if err == nil {
		if getRes.StatusCode == 401 || getRes.StatusCode == 403 {
			return nil, fmt.Errorf("HTTP %d: Sai tài khoản/mật khẩu Hikvision", getRes.StatusCode)
		}
		if getRes.StatusCode >= 200 && getRes.StatusCode < 300 && hikNetworkIfaceRe.MatchString(getRes.Body) {
			if hikDefaultGatewayRe.MatchString(getRes.Body) {
				body = patchXMLBlockTag(getRes.Body, "DefaultGateway", "ipAddress", gateway)
			} else {
				body = hikCloseIPAddrRe.ReplaceAllString(
					getRes.Body,
					fmt.Sprintf("<DefaultGateway><ipAddress>%s</ipAddress></DefaultGateway></IPAddress>", EscapeXML(gateway)),
				)
			}
		}
	}

	if body == "" {
		keepIP := camera.DisplayIP
		if keepIP == "" {
			keepIP = camera.IP
		}
		prefix := camera.PrefixLength
		if prefix <= 0 {
			prefix = 24
		}
		mask := netutil.PrefixToMask(prefix)
		body = fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<NetworkInterface version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema">
  <id>1</id>
  <IPAddress version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema">
    <ipVersion>v4</ipVersion>
    <addressingType>static</addressingType>
    <ipAddress>%s</ipAddress>
    <subnetMask>%s</subnetMask>
    <DefaultGateway><ipAddress>%s</ipAddress></DefaultGateway>
  </IPAddress>
</NetworkInterface>`, EscapeXML(keepIP), EscapeXML(mask), EscapeXML(gateway))
	}

	res, err := httpauth.Request(ctx, targetURL, httpauth.RequestOptions{
		Method:  "PUT",
		Headers: map[string]string{"Content-Type": "application/xml"},
		Body:    body,
		Auth:    auth,
		Timeout: 6 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return nil, fmt.Errorf("HTTP %d: Sai tài khoản/mật khẩu Hikvision", res.StatusCode)
	}
	if res.StatusCode >= 400 {
		return nil, fmt.Errorf("Hikvision ISAPI HTTP %d", res.StatusCode)
	}
	return &ProtocolResult{OK: true, Protocol: "Hikvision ISAPI"}, nil
}

// HikvisionSetTracking toggles Smart/Auto Tracking via Hikvision ISAPI.
func HikvisionSetTracking(ctx context.Context, camera model.Camera, auth *model.Auth, enabled bool) (*ProtocolResult, error) {
	base := BaseHTTPURL(camera)
	ch := clampChannel(camera.TrackingChannel)
	val := "false"
	if enabled {
		val = "true"
	}

	endpoints := []struct {
		url string
		xml string
	}{
		{
			url: fmt.Sprintf("%s/ISAPI/PTZCtrl/channels/%d/autoTrack", base, ch),
			xml: fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><autoTrack xmlns="http://www.hikvision.com/ver20/XMLSchema"><enabled>%s</enabled></autoTrack>`, val),
		},
		{
			url: fmt.Sprintf("%s/ISAPI/Smart/track/%d", base, ch),
			xml: fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><Track xmlns="http://www.hikvision.com/ver20/XMLSchema"><enabled>%s</enabled></Track>`, val),
		},
	}

	var lastErr error
	for _, ep := range endpoints {
		body := ep.xml
		if cur, err := httpauth.Request(ctx, ep.url, httpauth.RequestOptions{
			Method:  "GET",
			Auth:    auth,
			Timeout: 2500 * time.Millisecond,
		}); err == nil && cur.StatusCode >= 200 && cur.StatusCode < 300 && hikEnabledTagRe.MatchString(cur.Body) {
			body = patchXMLTag(cur.Body, "enabled", val)
		}

		res, err := httpauth.Request(ctx, ep.url, httpauth.RequestOptions{
			Method:  "PUT",
			Headers: map[string]string{"Content-Type": "application/xml"},
			Body:    body,
			Auth:    auth,
			Timeout: 5 * time.Second,
		})
		if err != nil {
			lastErr = err
			continue
		}
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return nil, fmt.Errorf("HTTP %d: Sai tài khoản/mật khẩu Hikvision", res.StatusCode)
		}
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			return &ProtocolResult{OK: true, Enabled: enabled, Protocol: "Hikvision ISAPI"}, nil
		}
		lastErr = fmt.Errorf("HTTP %d", res.StatusCode)
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("Camera Hikvision không hỗ trợ API AutoTrack")
}

// HikvisionGetDeviceInfo reads model/firmware/serial diagnostics from ISAPI deviceInfo.
func HikvisionGetDeviceInfo(ctx context.Context, camera model.Camera, auth *model.Auth) (*model.DeviceInfo, error) {
	res, err := httpauth.Request(ctx, BaseHTTPURL(camera)+"/ISAPI/System/deviceInfo", httpauth.RequestOptions{
		Method:  "GET",
		Auth:    auth,
		Timeout: 3500 * time.Millisecond,
	})
	if err != nil {
		return nil, err
	}
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return nil, fmt.Errorf("HTTP %d: Sai tài khoản/mật khẩu Hikvision", res.StatusCode)
	}
	if res.StatusCode >= 400 {
		return nil, fmt.Errorf("Hikvision ISAPI deviceInfo HTTP %d", res.StatusCode)
	}
	return &model.DeviceInfo{
		Manufacturer:       ExtractTag(res.Body, "manufacturer"),
		Model:              ExtractTag(res.Body, "model"),
		FirmwareVersion:    ExtractTag(res.Body, "firmwareVersion"),
		SerialNumber:       ExtractTag(res.Body, "serialNumber"),
		DeviceName:         ExtractTag(res.Body, "deviceName"),
		ResponseRecognized: hikDeviceInfoRecogRe.MatchString(res.Body),
	}, nil
}

// DahuaSetIP sets IP/DHCP/Gateway/DNS on a Dahua/KBVision camera via CGI.
func DahuaSetIP(ctx context.Context, camera model.Camera, auth *model.Auth, params SetNetworkParams) (*ProtocolResult, error) {
	prefix := params.PrefixLength
	if prefix <= 0 || prefix > 32 {
		prefix = 24
	}
	subnetMask := netutil.PrefixToMask(prefix)
	dhcpVal := "false"
	if params.DHCP {
		dhcpVal = "true"
	}

	pairs := [][2]string{
		{"action", "setConfig"},
		{"Network.eth0.DhcpEnable", dhcpVal},
	}
	if !params.DHCP {
		pairs = append(pairs,
			[2]string{"Network.eth0.IPAddress", params.IP},
			[2]string{"Network.eth0.SubnetMask", subnetMask},
		)
		if params.Gateway != "" {
			pairs = append(pairs, [2]string{"Network.eth0.DefaultGateway", params.Gateway})
		}
		if params.DNS != "" && netutil.IsValidIP(params.DNS) {
			pairs = append(pairs, [2]string{"Network.eth0.DnsServers[0]", params.DNS})
		}
		if params.DNS2 != "" && netutil.IsValidIP(params.DNS2) {
			pairs = append(pairs, [2]string{"Network.eth0.DnsServers[1]", params.DNS2})
		}
	}

	targetURL := BaseHTTPURL(camera) + "/cgi-bin/configManager.cgi?" + BuildDahuaQuery(pairs)
	res, err := httpauth.Request(ctx, targetURL, httpauth.RequestOptions{
		Method:  "GET",
		Auth:    auth,
		Timeout: 6 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return nil, fmt.Errorf("HTTP %d: Sai tài khoản/mật khẩu Dahua", res.StatusCode)
	}
	if res.StatusCode >= 400 || !IsDahuaOK(res.Body) {
		snippet := res.Body
		if len(snippet) > 100 {
			snippet = snippet[:100]
		}
		return nil, fmt.Errorf("Dahua CGI HTTP %d: %s", res.StatusCode, snippet)
	}
	return &ProtocolResult{OK: true, Protocol: "Dahua CGI"}, nil
}

// DahuaSetGatewayOnly updates only Network.eth0.DefaultGateway via Dahua CGI.
func DahuaSetGatewayOnly(ctx context.Context, camera model.Camera, auth *model.Auth, gateway string) (*ProtocolResult, error) {
	q := BuildDahuaQuery([][2]string{
		{"action", "setConfig"},
		{"Network.eth0.DefaultGateway", gateway},
	})
	res, err := httpauth.Request(ctx, BaseHTTPURL(camera)+"/cgi-bin/configManager.cgi?"+q, httpauth.RequestOptions{
		Method:  "GET",
		Auth:    auth,
		Timeout: 6 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return nil, fmt.Errorf("HTTP %d: Sai tài khoản/mật khẩu Dahua", res.StatusCode)
	}
	if res.StatusCode >= 400 || !IsDahuaOK(res.Body) {
		snippet := res.Body
		if len(snippet) > 100 {
			snippet = snippet[:100]
		}
		return nil, fmt.Errorf("Dahua CGI HTTP %d: %s", res.StatusCode, snippet)
	}
	return &ProtocolResult{OK: true, Protocol: "Dahua CGI"}, nil
}

// DahuaSetTracking toggles Auto-Tracking on Dahua/KBVision cameras.
func DahuaSetTracking(ctx context.Context, camera model.Camera, auth *model.Auth, enabled bool) (*ProtocolResult, error) {
	val := "false"
	if enabled {
		val = "true"
	}
	base := BaseHTTPURL(camera)
	ch := clampChannel(camera.TrackingChannel) - 1

	queries := []string{
		fmt.Sprintf("action=setConfig&PTZAutoTrack[%d].Enable=%s", ch, val),
		fmt.Sprintf("action=setConfig&PtzAutoTrack[%d].Enable=%s", ch, val),
		fmt.Sprintf("action=setConfig&SmartTrack[%d].Enable=%s", ch, val),
	}

	var lastErr error
	for _, q := range queries {
		res, err := httpauth.Request(ctx, base+"/cgi-bin/configManager.cgi?"+q, httpauth.RequestOptions{
			Method:  "GET",
			Auth:    auth,
			Timeout: 5 * time.Second,
		})
		if err != nil {
			lastErr = err
			continue
		}
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return nil, fmt.Errorf("HTTP %d: Sai tài khoản/mật khẩu Dahua", res.StatusCode)
		}
		if res.StatusCode >= 200 && res.StatusCode < 300 && IsDahuaOK(res.Body) {
			return &ProtocolResult{OK: true, Enabled: enabled, Protocol: "Dahua CGI"}, nil
		}
		lastErr = fmt.Errorf("HTTP %d", res.StatusCode)
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("Camera Dahua/KBVision không hỗ trợ PTZAutoTrack CGI")
}

// GetCameraTrackingStatus queries current Auto-Tracking status for Hikvision or Dahua.
func GetCameraTrackingStatus(ctx context.Context, camera model.Camera, auth *model.Auth) TrackingStatusResult {
	if auth == nil || auth.Username == "" {
		return TrackingStatusResult{Supported: false, State: "unknown", Reason: "Cần nhập tài khoản camera để đọc trạng thái"}
	}
	if camera.CameraType == "fixed" {
		return TrackingStatusResult{Supported: false, State: "not_applicable", Reason: "Mắt camera cố định không có tracking PTZ"}
	}

	base := BaseHTTPURL(camera)
	brand := camera.ProtocolOverride
	if brand == "" || brand == "auto" {
		brand = DetectBrand(camera)
	}
	ch := clampChannel(camera.TrackingChannel)

	if brand == "onvif" {
		onvifOK := camera.OnvifSupported != nil && *camera.OnvifSupported
		if !onvifOK || camera.PTZXAddr == "" {
			return TrackingStatusResult{
				Supported: false,
				State:     "unknown",
				Reason:    "Chưa xác nhận được camera và dịch vụ ONVIF PTZ; chọn đúng hãng hoặc kiểm tra cổng HTTP/ONVIF",
			}
		}
		return TrackingStatusResult{
			Supported: false,
			State:     "unsupported",
			Reason:    "ONVIF không cung cấp API chuẩn để đọc trạng thái Auto Tracking; cần chọn giao thức hãng được camera hỗ trợ",
		}
	}

	if brand != "hikvision" && brand != "dahua" {
		return TrackingStatusResult{
			Supported: false,
			State:     "unsupported",
			Reason:    fmt.Sprintf("Chưa có API đọc tracking cho giao thức %s", brand),
		}
	}

	var deviceInfo *model.DeviceInfo
	deviceInfoErr := ""
	if brand == "hikvision" && (camera.Model == "" || camera.FirmwareVersion == "") {
		if info, err := HikvisionGetDeviceInfo(ctx, camera, auth); err == nil {
			deviceInfo = info
		} else {
			deviceInfoErr = err.Error()
		}
	}

	authRejected := false
	endpointResponded := false
	endpointNotFound := false

	if brand == "hikvision" {
		eps := []string{
			fmt.Sprintf("/ISAPI/PTZCtrl/channels/%d/autoTrack", ch),
			fmt.Sprintf("/ISAPI/Smart/track/%d", ch),
		}
		for _, ep := range eps {
			res, err := httpauth.Request(ctx, base+ep, httpauth.RequestOptions{
				Method:  "GET",
				Auth:    auth,
				Timeout: 2200 * time.Millisecond,
			})
			if err != nil {
				continue
			}
			if res.StatusCode == 401 || res.StatusCode == 403 {
				authRejected = true
				continue
			}
			if res.StatusCode == 404 {
				endpointNotFound = true
				continue
			}
			if res.StatusCode >= 200 && res.StatusCode < 300 {
				endpointResponded = true
				enabledVal := strings.ToLower(ExtractTag(res.Body, "enabled"))
				if enabledVal == "true" || enabledVal == "false" {
					enabled := enabledVal == "true"
					state := "disabled"
					if enabled {
						state = "enabled"
					}
					return TrackingStatusResult{
						Supported:  true,
						Enabled:    enabled,
						State:      state,
						Protocol:   "Hikvision ISAPI",
						DeviceInfo: deviceInfo,
					}
				}
			}
		}
	}

	if brand == "dahua" {
		chIdx := ch - 1
		for _, key := range []string{"PTZAutoTrack", "PtzAutoTrack", "SmartTrack"} {
			res, err := httpauth.Request(ctx, fmt.Sprintf("%s/cgi-bin/configManager.cgi?action=getConfig&name=%s", base, key), httpauth.RequestOptions{
				Method:  "GET",
				Auth:    auth,
				Timeout: 2200 * time.Millisecond,
			})
			if err != nil {
				continue
			}
			if res.StatusCode == 401 || res.StatusCode == 403 {
				authRejected = true
				continue
			}
			if res.StatusCode == 404 {
				endpointNotFound = true
				continue
			}
			if res.StatusCode >= 200 && res.StatusCode < 300 {
				endpointResponded = true
				lineRe := regexp.MustCompile(fmt.Sprintf(`(?i)%s\[%d\]\.Enable=`, regexp.QuoteMeta(key), chIdx))
				for _, line := range strings.Split(strings.ReplaceAll(res.Body, "\r\n", "\n"), "\n") {
					if lineRe.MatchString(line) {
						enabled := dahuaEnableTrueRe.MatchString(line)
						state := "disabled"
						if enabled {
							state = "enabled"
						}
						return TrackingStatusResult{
							Supported: true,
							Enabled:   enabled,
							State:     state,
							Protocol:  "Dahua CGI",
						}
					}
				}
			}
		}
	}

	if authRejected {
		return TrackingStatusResult{
			Supported:  false,
			State:      "unknown",
			Reason:     "Camera từ chối đăng nhập; kiểm tra tài khoản/mật khẩu",
			DeviceInfo: deviceInfo,
		}
	}

	if endpointNotFound {
		var parts []string
		if deviceInfo != nil {
			if deviceInfo.Model != "" {
				parts = append(parts, deviceInfo.Model)
			}
			if deviceInfo.FirmwareVersion != "" {
				parts = append(parts, deviceInfo.FirmwareVersion)
			}
		}
		diagnostic := ""
		if len(parts) > 0 {
			diagnostic = "Thiết bị nhận diện: " + strings.Join(parts, " / ")
		} else if deviceInfoErr != "" {
			diagnostic = "Không đọc được thông tin thiết bị: " + deviceInfoErr
		} else if deviceInfo != nil && !deviceInfo.ResponseRecognized {
			diagnostic = "ISAPI deviceInfo trả HTTP 200 nhưng nội dung không có định dạng thông tin Hikvision; kiểm tra IP/cổng/thiết bị"
		}
		protoName := "Dahua CGI"
		if brand == "hikvision" {
			protoName = "Hikvision ISAPI"
		}
		reason := fmt.Sprintf("%s trả HTTP 404 cho API trạng thái tracking; kiểm tra hãng, cổng HTTP và firmware", protoName)
		if diagnostic != "" {
			reason += " · " + diagnostic
		}
		return TrackingStatusResult{
			Supported:  false,
			State:      "unsupported",
			Reason:     reason,
			DeviceInfo: deviceInfo,
		}
	}

	if camera.CameraType == "ptz" || camera.CameraType == "dual" || camera.PTZXAddr != "" {
		reason := "Camera PTZ không phản hồi API trạng thái Auto Tracking"
		if endpointResponded {
			reason = "Camera PTZ phản hồi nhưng không cung cấp trạng thái Auto Tracking"
		}
		return TrackingStatusResult{
			Supported:  false,
			State:      "unsupported",
			Reason:     reason,
			DeviceInfo: deviceInfo,
		}
	}

	return TrackingStatusResult{
		Supported:  false,
		State:      "unknown",
		Reason:     "Chưa xác định được mắt PTZ hoặc API trạng thái tracking",
		DeviceInfo: deviceInfo,
	}
}

func resolveHikvisionUser(ctx context.Context, base string, auth *model.Auth, username string) (string, string) {
	userID := "1"
	userLevel := "Administrator"
	res, err := httpauth.Request(ctx, base+"/ISAPI/Security/users", httpauth.RequestOptions{
		Method:  "GET",
		Auth:    auth,
		Timeout: 3 * time.Second,
	})
	if err != nil || res.StatusCode < 200 || res.StatusCode >= 300 {
		return userID, userLevel
	}
	for _, blk := range hikUserBlockRe.FindAllString(res.Body, -1) {
		uName := ExtractTag(blk, "userName")
		if uName != "" && strings.EqualFold(uName, username) {
			if id := ExtractTag(blk, "id"); id != "" {
				userID = id
			}
			if lvl := ExtractTag(blk, "userLevel"); lvl != "" {
				userLevel = lvl
			}
			break
		}
	}
	return userID, userLevel
}

// SetCameraPassword updates a camera's password via Hikvision ISAPI or Dahua CGI.
func SetCameraPassword(ctx context.Context, camera model.Camera, auth *model.Auth, newPassword string) (*ProtocolResult, error) {
	base := BaseHTTPURL(camera)
	brand := camera.ProtocolOverride
	if brand == "" || brand == "auto" {
		brand = DetectBrand(camera)
	}
	username := "admin"
	oldPass := ""
	if auth != nil {
		if auth.Username != "" {
			username = auth.Username
		}
		oldPass = auth.Password
	}

	if brand == "hikvision" {
		userID, userLevel := resolveHikvisionUser(ctx, base, auth, username)
		xmlStr := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<User xmlns="http://www.hikvision.com/ver20/XMLSchema" version="2.0">
  <id>%s</id>
  <userName>%s</userName>
  <userLevel>%s</userLevel>
  <password>%s</password>
</User>`, EscapeXML(userID), EscapeXML(username), EscapeXML(userLevel), EscapeXML(newPassword))

		res, err := httpauth.Request(ctx, base+"/ISAPI/Security/users/"+url.PathEscape(userID), httpauth.RequestOptions{
			Method:  "PUT",
			Headers: map[string]string{"Content-Type": "application/xml"},
			Body:    xmlStr,
			Auth:    auth,
			Timeout: 5 * time.Second,
		})
		if err != nil {
			return nil, err
		}
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return nil, fmt.Errorf("HTTP %d: Sai mật khẩu hiện tại", res.StatusCode)
		}
		if res.StatusCode >= 400 {
			return nil, fmt.Errorf("Hikvision ISAPI HTTP %d", res.StatusCode)
		}
		return &ProtocolResult{OK: true, Protocol: "Hikvision ISAPI"}, nil
	}

	if brand == "dahua" {
		q := BuildDahuaQuery([][2]string{
			{"action", "modifyPassword"},
			{"name", username},
			{"pwd", newPassword},
			{"oldpwd", oldPass},
		})
		res, err := httpauth.Request(ctx, base+"/cgi-bin/userManager.cgi?"+q, httpauth.RequestOptions{
			Method:  "GET",
			Auth:    auth,
			Timeout: 5 * time.Second,
		})
		if err != nil {
			return nil, err
		}
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return nil, fmt.Errorf("HTTP %d: Sai mật khẩu hiện tại", res.StatusCode)
		}
		if res.StatusCode >= 400 || !IsDahuaOK(res.Body) {
			return nil, fmt.Errorf("Dahua CGI HTTP %d", res.StatusCode)
		}
		return &ProtocolResult{OK: true, Protocol: "Dahua CGI"}, nil
	}

	return nil, errors.New("Đổi mật khẩu hàng loạt hỗ trợ Hikvision ISAPI / Dahua CGI")
}

// SyncCameraTime synchronizes manual time & timezone (disabling NTP) on Hikvision/Dahua.
func SyncCameraTime(ctx context.Context, camera model.Camera, auth *model.Auth, gmtOffset int, localISO string) (*ProtocolResult, error) {
	base := BaseHTTPURL(camera)
	brand := camera.ProtocolOverride
	if brand == "" || brand == "auto" {
		brand = DetectBrand(camera)
	}
	sign := "-"
	if gmtOffset < 0 {
		sign = "+"
	}
	absH := int(math.Abs(float64(gmtOffset)))
	tzStr := fmt.Sprintf("CST%s%02d:00:00", sign, absH)

	if brand == "hikvision" {
		xmlStr := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<Time xmlns="http://www.hikvision.com/ver20/XMLSchema" version="2.0">
  <timeMode>manual</timeMode>
  <localTime>%s</localTime>
  <timeZone>%s</timeZone>
</Time>`, EscapeXML(localISO), EscapeXML(tzStr))

		res, err := httpauth.Request(ctx, base+"/ISAPI/System/time", httpauth.RequestOptions{
			Method:  "PUT",
			Headers: map[string]string{"Content-Type": "application/xml"},
			Body:    xmlStr,
			Auth:    auth,
			Timeout: 5 * time.Second,
		})
		if err != nil {
			return nil, err
		}
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return nil, fmt.Errorf("HTTP %d: Sai mật khẩu", res.StatusCode)
		}
		if res.StatusCode >= 400 {
			return nil, fmt.Errorf("Hikvision ISAPI HTTP %d", res.StatusCode)
		}
		return &ProtocolResult{OK: true, Protocol: "Hikvision ISAPI"}, nil
	}

	if brand == "dahua" {
		formatted := strings.ReplaceAll(localISO, "T", " ")
		if len(formatted) > 19 {
			formatted = formatted[:19]
		}
		q := BuildDahuaQuery([][2]string{
			{"action", "setCurrentTime"},
			{"time", formatted},
		})
		res, err := httpauth.Request(ctx, base+"/cgi-bin/global.cgi?"+q, httpauth.RequestOptions{
			Method:  "GET",
			Auth:    auth,
			Timeout: 5 * time.Second,
		})
		if err != nil {
			return nil, err
		}
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return nil, fmt.Errorf("HTTP %d: Sai mật khẩu", res.StatusCode)
		}
		if res.StatusCode >= 400 || !IsDahuaOK(res.Body) {
			return nil, fmt.Errorf("Dahua CGI HTTP %d", res.StatusCode)
		}
		return &ProtocolResult{OK: true, Protocol: "Dahua CGI"}, nil
	}

	return nil, errors.New("Đồng bộ giờ hỗ trợ Hikvision ISAPI / Dahua CGI")
}

func putHikvisionStreamChannel(ctx context.Context, base, channelID string, auth *model.Auth, fps, bitrate int, bitrateType string, iframe int, changeIframe bool, codec string) error {
	targetURL := base + "/ISAPI/Streaming/channels/" + channelID
	qualityType := "VBR"
	if bitrateType == "CBR" {
		qualityType = "CBR"
	}
	maxFrameRate := fps * 100
	xmlStr := ""

	if getRes, err := httpauth.Request(ctx, targetURL, httpauth.RequestOptions{
		Method:  "GET",
		Auth:    auth,
		Timeout: 3 * time.Second,
	}); err == nil {
		if getRes.StatusCode == 401 || getRes.StatusCode == 403 {
			return fmt.Errorf("HTTP %d: Sai mật khẩu", getRes.StatusCode)
		}
		if getRes.StatusCode >= 200 && getRes.StatusCode < 300 && hikStreamingChanRe.MatchString(getRes.Body) {
			patched := getRes.Body
			if maxFrameRate > 0 {
				patched = patchXMLTag(patched, "maxFrameRate", strconv.Itoa(maxFrameRate))
			}
			patched = patchXMLTag(patched, "videoQualityControlType", qualityType)
			if bitrate > 0 {
				patched = patchXMLTag(patched, "constantBitRate", strconv.Itoa(bitrate))
				patched = patchXMLTag(patched, "vbrUpperCap", strconv.Itoa(bitrate))
			}
			if changeIframe && iframe > 0 {
				patched = patchXMLTag(patched, "GovLength", strconv.Itoa(iframe))
			}
			if codec != "" && codec != "keep" {
				patched = patchXMLTag(patched, "videoCodecType", codec)
			}
			xmlStr = patched
		}
	}

	if xmlStr == "" {
		codecXML := ""
		if codec != "" && codec != "keep" {
			codecXML = fmt.Sprintf("<videoCodecType>%s</videoCodecType>", EscapeXML(codec))
		}
		govXML := ""
		if changeIframe && iframe > 0 {
			govXML = fmt.Sprintf("<GovLength>%d</GovLength>", iframe)
		}
		xmlStr = fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<StreamingChannel xmlns="http://www.hikvision.com/ver20/XMLSchema" version="2.0">
  <id>%s</id>
  <Video>
    %s
    <maxFrameRate>%d</maxFrameRate>
    <videoQualityControlType>%s</videoQualityControlType>
    <constantBitRate>%d</constantBitRate>
    <vbrUpperCap>%d</vbrUpperCap>
    %s
  </Video>
</StreamingChannel>`, EscapeXML(channelID), codecXML, maxFrameRate, qualityType, bitrate, bitrate, govXML)
	}

	res, err := httpauth.Request(ctx, targetURL, httpauth.RequestOptions{
		Method:  "PUT",
		Headers: map[string]string{"Content-Type": "application/xml"},
		Body:    xmlStr,
		Auth:    auth,
		Timeout: 5 * time.Second,
	})
	if err != nil {
		return err
	}
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return fmt.Errorf("HTTP %d: Sai mật khẩu", res.StatusCode)
	}
	if res.StatusCode >= 400 {
		return fmt.Errorf("Hikvision ISAPI HTTP %d (kênh %s)", res.StatusCode, channelID)
	}
	return nil
}

// SetCameraVideoConfig updates Main + Sub stream FPS/Bitrate/I-frame/Codec and optional motion flags.
func SetCameraVideoConfig(ctx context.Context, camera model.Camera, auth *model.Auth, cfg model.VideoConfig) (*ProtocolResult, error) {
	base := BaseHTTPURL(camera)
	brand := camera.ProtocolOverride
	if brand == "" || brand == "auto" {
		brand = DetectBrand(camera)
	}

	if brand == "hikvision" {
		if err := putHikvisionStreamChannel(ctx, base, "101", auth, cfg.MainFPS, cfg.MainBitrate, cfg.BitrateType, cfg.MainIframe, cfg.ChangeIframe, ""); err != nil {
			return nil, err
		}
		if cfg.SubFPS > 0 && cfg.SubBitrate > 0 {
			if err := putHikvisionStreamChannel(ctx, base, "102", auth, cfg.SubFPS, cfg.SubBitrate, cfg.BitrateType, cfg.SubIframe, cfg.ChangeIframe, cfg.SubCodec); err != nil {
				return nil, err
			}
		}
		if cfg.DisableDynAnalysis || cfg.DisableMotionEvent {
			mdURL := base + "/ISAPI/System/Video/inputs/channels/1/motionDetection"
			mdBody := ""
			if getMd, err := httpauth.Request(ctx, mdURL, httpauth.RequestOptions{
				Method:  "GET",
				Auth:    auth,
				Timeout: 2500 * time.Millisecond,
			}); err == nil && getMd.StatusCode >= 200 && getMd.StatusCode < 300 && hikMotionDetectRe.MatchString(getMd.Body) {
				mdBody = getMd.Body
				if cfg.DisableMotionEvent {
					mdBody = patchXMLTag(mdBody, "enabled", "false")
				}
				if cfg.DisableDynAnalysis {
					mdBody = patchXMLTag(mdBody, "enableHighlight", "false")
				}
			} else {
				var sb strings.Builder
				sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<MotionDetection xmlns="http://www.hikvision.com/ver20/XMLSchema" version="2.0">` + "\n")
				if cfg.DisableMotionEvent {
					sb.WriteString("  <enabled>false</enabled>\n")
				}
				if cfg.DisableDynAnalysis {
					sb.WriteString("  <enableHighlight>false</enableHighlight>\n")
				}
				sb.WriteString("</MotionDetection>")
				mdBody = sb.String()
			}
			_, _ = httpauth.Request(ctx, mdURL, httpauth.RequestOptions{
				Method:  "PUT",
				Headers: map[string]string{"Content-Type": "application/xml"},
				Body:    mdBody,
				Auth:    auth,
				Timeout: 4 * time.Second,
			})
		}
		return &ProtocolResult{OK: true, Protocol: "Hikvision ISAPI"}, nil
	}

	if brand == "dahua" {
		brControl := "VBR"
		if cfg.BitrateType == "CBR" {
			brControl = "CBR"
		}
		pairs := [][2]string{
			{"action", "setConfig"},
			{"Encode[0].MainFormat[0].Video.FPS", strconv.Itoa(cfg.MainFPS)},
			{"Encode[0].MainFormat[0].Video.BitRate", strconv.Itoa(cfg.MainBitrate)},
			{"Encode[0].MainFormat[0].Video.BitRateControl", brControl},
			{"Encode[0].ExtraFormat[0].Video.FPS", strconv.Itoa(cfg.SubFPS)},
			{"Encode[0].ExtraFormat[0].Video.BitRate", strconv.Itoa(cfg.SubBitrate)},
		}
		if cfg.ChangeIframe {
			if cfg.MainIframe > 0 {
				pairs = append(pairs, [2]string{"Encode[0].MainFormat[0].Video.GOP", strconv.Itoa(cfg.MainIframe)})
			}
			if cfg.SubIframe > 0 {
				pairs = append(pairs, [2]string{"Encode[0].ExtraFormat[0].Video.GOP", strconv.Itoa(cfg.SubIframe)})
			}
		}
		if cfg.SubCodec != "" && cfg.SubCodec != "keep" {
			pairs = append(pairs, [2]string{"Encode[0].ExtraFormat[0].Video.Compression", cfg.SubCodec})
		}
		if cfg.DisableMotionEvent {
			pairs = append(pairs, [2]string{"MotionDetect[0].Enable", "false"})
		}
		if cfg.DisableDynAnalysis {
			pairs = append(pairs, [2]string{"VideoAnalyseGlobal[0].Enable", "false"})
		}

		res, err := httpauth.Request(ctx, base+"/cgi-bin/configManager.cgi?"+BuildDahuaQuery(pairs), httpauth.RequestOptions{
			Method:  "GET",
			Auth:    auth,
			Timeout: 5 * time.Second,
		})
		if err != nil {
			return nil, err
		}
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return nil, fmt.Errorf("HTTP %d: Sai mật khẩu", res.StatusCode)
		}
		if res.StatusCode >= 400 || !IsDahuaOK(res.Body) {
			return nil, fmt.Errorf("Dahua CGI HTTP %d", res.StatusCode)
		}
		return &ProtocolResult{OK: true, Protocol: "Dahua CGI"}, nil
	}

	return nil, errors.New("Cấu hình FPS/Bitrate hỗ trợ Hikvision ISAPI / Dahua CGI")
}

// SetCameraOsd updates the OSD channel title overlay on Hikvision/Dahua.
func SetCameraOsd(ctx context.Context, camera model.Camera, auth *model.Auth, channelName string, enableDisplay bool) (*ProtocolResult, error) {
	base := BaseHTTPURL(camera)
	brand := camera.ProtocolOverride
	if brand == "" || brand == "auto" {
		brand = DetectBrand(camera)
	}
	enVal := "false"
	if enableDisplay {
		enVal = "true"
	}

	if brand == "hikvision" {
		targetURL := base + "/ISAPI/System/Video/inputs/channels/1/overlays"
		xmlStr := ""

		if getRes, err := httpauth.Request(ctx, targetURL, httpauth.RequestOptions{
			Method:  "GET",
			Auth:    auth,
			Timeout: 3 * time.Second,
		}); err == nil {
			if getRes.StatusCode == 401 || getRes.StatusCode == 403 {
				return nil, fmt.Errorf("HTTP %d: Sai mật khẩu", getRes.StatusCode)
			}
			if getRes.StatusCode >= 200 && getRes.StatusCode < 300 && hikVideoOverlayRe.MatchString(getRes.Body) {
				patched := patchXMLBlockTag(getRes.Body, "channelNameOverlay", "enabled", enVal)
				patched = patchXMLBlockTag(patched, "channelNameOverlay", "channelName", channelName)
				xmlStr = patched
			}
		}

		if xmlStr == "" {
			xmlStr = fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<VideoOverlay xmlns="http://www.hikvision.com/ver20/XMLSchema" version="2.0">
  <channelNameOverlay>
    <enabled>%s</enabled>
    <channelName>%s</channelName>
  </channelNameOverlay>
</VideoOverlay>`, enVal, EscapeXML(channelName))
		}

		res, err := httpauth.Request(ctx, targetURL, httpauth.RequestOptions{
			Method:  "PUT",
			Headers: map[string]string{"Content-Type": "application/xml"},
			Body:    xmlStr,
			Auth:    auth,
			Timeout: 5 * time.Second,
		})
		if err != nil {
			return nil, err
		}
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return nil, fmt.Errorf("HTTP %d: Sai mật khẩu", res.StatusCode)
		}
		if res.StatusCode >= 400 {
			return nil, fmt.Errorf("Hikvision ISAPI HTTP %d", res.StatusCode)
		}
		return &ProtocolResult{OK: true, Protocol: "Hikvision ISAPI"}, nil
	}

	if brand == "dahua" {
		q := BuildDahuaQuery([][2]string{
			{"action", "setConfig"},
			{"VideoWidget[0].ChannelTitle.Name", channelName},
			{"VideoWidget[0].ChannelTitle.EncodeBlend", enVal},
		})
		res, err := httpauth.Request(ctx, base+"/cgi-bin/configManager.cgi?"+q, httpauth.RequestOptions{
			Method:  "GET",
			Auth:    auth,
			Timeout: 5 * time.Second,
		})
		if err != nil {
			return nil, err
		}
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return nil, fmt.Errorf("HTTP %d: Sai mật khẩu", res.StatusCode)
		}
		if res.StatusCode >= 400 || !IsDahuaOK(res.Body) {
			return nil, fmt.Errorf("Dahua CGI HTTP %d", res.StatusCode)
		}
		return &ProtocolResult{OK: true, Protocol: "Dahua CGI"}, nil
	}

	return nil, errors.New("Cấu hình OSD hỗ trợ Hikvision ISAPI / Dahua CGI")
}
