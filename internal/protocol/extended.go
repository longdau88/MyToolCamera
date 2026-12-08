package protocol

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"mytoolcamera/internal/httpauth"
	"mytoolcamera/internal/model"
)

const maxSnapshotBytes = 5 * 1024 * 1024

// RebootCamera reboots a camera using vendor ISAPI/CGI or ONVIF SystemReboot.
func RebootCamera(ctx context.Context, camera model.Camera, auth *model.Auth) (*ProtocolResult, error) {
	base := BaseHTTPURL(camera)
	brand := camera.ProtocolOverride
	if brand == "" || brand == "auto" {
		brand = DetectBrand(camera)
	}

	var errs []string

	if brand == "hikvision" {
		res, err := httpauth.Request(ctx, base+"/ISAPI/System/reboot", httpauth.RequestOptions{
			Method:  "PUT",
			Auth:    auth,
			Timeout: 5 * time.Second,
		})
		if err == nil {
			if res.StatusCode == 401 || res.StatusCode == 403 {
				return nil, fmt.Errorf("HTTP %d: Sai tài khoản/mật khẩu Hikvision", res.StatusCode)
			}
			if res.StatusCode >= 200 && res.StatusCode < 300 {
				return &ProtocolResult{OK: true, RebootNeeded: true, Protocol: "Hikvision ISAPI"}, nil
			}
			errs = append(errs, fmt.Sprintf("Hikvision ISAPI HTTP %d", res.StatusCode))
		} else {
			errs = append(errs, "Hikvision ISAPI: "+err.Error())
		}
	}

	if brand == "dahua" {
		res, err := httpauth.Request(ctx, base+"/cgi-bin/magicBox.cgi?action=reboot", httpauth.RequestOptions{
			Method:  "GET",
			Auth:    auth,
			Timeout: 5 * time.Second,
		})
		if err == nil {
			if res.StatusCode == 401 || res.StatusCode == 403 {
				return nil, fmt.Errorf("HTTP %d: Sai tài khoản/mật khẩu Dahua", res.StatusCode)
			}
			if res.StatusCode >= 200 && res.StatusCode < 300 && IsDahuaOK(res.Body) {
				return &ProtocolResult{OK: true, RebootNeeded: true, Protocol: "Dahua CGI"}, nil
			}
			errs = append(errs, fmt.Sprintf("Dahua CGI HTTP %d", res.StatusCode))
		} else {
			errs = append(errs, "Dahua CGI: "+err.Error())
		}
	}

	if camera.OnvifSupported == nil || *camera.OnvifSupported {
		port := camera.Port
		if port <= 0 {
			port = 80
		}
		xaddr := camera.XAddr
		if xaddr == "" {
			xaddr = fmt.Sprintf("http://%s:%d/onvif/device_service", camera.IP, port)
		}
		res, err := SystemReboot(ctx, xaddr, auth)
		if err == nil {
			return res, nil
		}
		errs = append(errs, "ONVIF: "+err.Error())
	}

	if len(errs) == 0 {
		return nil, errors.New("Không thể gửi lệnh khởi động lại camera")
	}
	return nil, errors.New(strings.Join(errs, " | "))
}

func looksLikeImage(res *httpauth.Response) bool {
	if res == nil || len(res.RawBody) < 4 {
		return false
	}
	ct := strings.ToLower(res.Headers.Get("Content-Type"))
	// JPEG SOI (FF D8) or PNG signature (89 50 4E 47)
	isJpeg := res.RawBody[0] == 0xFF && res.RawBody[1] == 0xD8
	isPng := res.RawBody[0] == 0x89 && res.RawBody[1] == 0x50 && res.RawBody[2] == 0x4E && res.RawBody[3] == 0x47
	return isJpeg || isPng || strings.HasPrefix(ct, "image/")
}

// GetCameraSnapshot fetches a live JPEG/PNG snapshot from a camera via ISAPI, Dahua CGI, or ONVIF.
func GetCameraSnapshot(ctx context.Context, camera model.Camera, auth *model.Auth) ([]byte, string, error) {
	base := BaseHTTPURL(camera)
	brand := camera.ProtocolOverride
	if brand == "" || brand == "auto" {
		brand = DetectBrand(camera)
	}

	tryFetch := func(targetURL string) ([]byte, string, int, error) {
		res, err := httpauth.Request(ctx, targetURL, httpauth.RequestOptions{
			Method:           "GET",
			Auth:             auth,
			Timeout:          5 * time.Second,
			MaxResponseBytes: maxSnapshotBytes,
		})
		if err != nil {
			return nil, "", 0, err
		}
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return nil, "", res.StatusCode, fmt.Errorf("HTTP %d: Sai tài khoản/mật khẩu camera", res.StatusCode)
		}
		if res.StatusCode >= 200 && res.StatusCode < 300 && looksLikeImage(res) {
			ct := res.Headers.Get("Content-Type")
			if !strings.HasPrefix(strings.ToLower(ct), "image/") {
				ct = "image/jpeg"
			}
			return res.RawBody, ct, res.StatusCode, nil
		}
		return nil, "", res.StatusCode, fmt.Errorf("HTTP %d (không phải dữ liệu ảnh)", res.StatusCode)
	}

	var candidates []string
	switch brand {
	case "hikvision":
		candidates = []string{
			base + "/ISAPI/Streaming/channels/101/picture",
			base + "/ISAPI/Streaming/channels/1/picture",
		}
	case "dahua":
		candidates = []string{
			base + "/cgi-bin/snapshot.cgi?channel=1",
			base + "/cgi-bin/snapshot.cgi?channel=0",
		}
	default:
		candidates = []string{
			base + "/ISAPI/Streaming/channels/101/picture",
			base + "/cgi-bin/snapshot.cgi?channel=1",
			base + "/snap.jpg",
		}
	}

	// If ONVIF Media service is available, resolve its official GetSnapshotUri first for non-Hik/Dahua
	if brand == "onvif" || brand == "uniview" {
		mediaURL := camera.MediaXAddr
		if mediaURL == "" && (camera.OnvifSupported != nil && *camera.OnvifSupported) {
			mediaURL = base + "/onvif/media_service"
		}
		if mediaURL != "" {
			if snapURI, err := GetSnapshotURI(ctx, mediaURL, camera.ProfileToken, auth); err == nil && snapURI != "" {
				candidates = append([]string{snapURI}, candidates...)
			}
		}
	}

	var lastErr error
	for _, u := range candidates {
		data, ct, status, err := tryFetch(u)
		if err == nil {
			return data, ct, nil
		}
		if status == 401 || status == 403 {
			return nil, "", err
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, "", fmt.Errorf("Không lấy được ảnh chụp nhanh: %w", lastErr)
	}
	return nil, "", errors.New("Camera không hỗ trợ lấy ảnh Snapshot")
}

// ActivateCamera performs first-time factory activation on Hikvision (ISAPI/SADP) or Dahua.
func ActivateCamera(ctx context.Context, camera model.Camera, password, localIP string) (*ProtocolResult, error) {
	if strings.TrimSpace(password) == "" {
		return nil, errors.New("Vui lòng nhập mật khẩu kích hoạt")
	}
	base := BaseHTTPURL(camera)
	brand := camera.ProtocolOverride
	if brand == "" || brand == "auto" {
		brand = DetectBrand(camera)
	}

	var errs []string
	if brand == "hikvision" || camera.SadpSupported {
		xmlStr := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<ActivateInfo xmlns="http://www.hikvision.com/ver20/XMLSchema" version="2.0">
  <password>%s</password>
</ActivateInfo>`, EscapeXML(password))

		res, err := httpauth.Request(ctx, base+"/ISAPI/System/activate", httpauth.RequestOptions{
			Method:  "PUT",
			Headers: map[string]string{"Content-Type": "application/xml"},
			Body:    xmlStr,
			Timeout: 5 * time.Second,
		})
		if err == nil && res.StatusCode >= 200 && res.StatusCode < 300 {
			return &ProtocolResult{OK: true, Protocol: "Hikvision ISAPI"}, nil
		}
		if err != nil {
			errs = append(errs, "Hikvision ISAPI: "+err.Error())
		} else {
			errs = append(errs, fmt.Sprintf("Hikvision ISAPI HTTP %d", res.StatusCode))
		}

		if camera.MAC != "" {
			res, err := SadpActivate(ctx, camera, password, localIP, 3500*time.Millisecond)
			if err == nil {
				return res, nil
			}
			errs = append(errs, "Hikvision SADP: "+err.Error())
		}
		return nil, errors.New(strings.Join(errs, " | "))
	}

	if brand == "dahua" {
		q := BuildDahuaQuery([][2]string{
			{"action", "initDevAccount"},
			{"user", "admin"},
			{"pwd", password},
		})
		res, err := httpauth.Request(ctx, base+"/cgi-bin/userManager.cgi?"+q, httpauth.RequestOptions{
			Method:  "GET",
			Timeout: 5 * time.Second,
		})
		if err == nil && res.StatusCode >= 200 && res.StatusCode < 300 && IsDahuaOK(res.Body) {
			return &ProtocolResult{OK: true, Protocol: "Dahua CGI"}, nil
		}
		if err != nil {
			return nil, fmt.Errorf("Dahua CGI: %w", err)
		}
		return nil, fmt.Errorf("Dahua CGI HTTP %d (camera có thể đã được kích hoạt)", res.StatusCode)
	}

	return nil, errors.New("Kích hoạt mới hỗ trợ Hikvision (ISAPI/SADP) và Dahua CGI")
}

// ConfigureCameraOnvif enables/disables ONVIF and optionally creates/updates an ONVIF user.
func ConfigureCameraOnvif(ctx context.Context, camera model.Camera, auth *model.Auth, cfg model.OnvifConfig) (*ProtocolResult, error) {
	base := BaseHTTPURL(camera)
	brand := camera.ProtocolOverride
	if brand == "" || brand == "auto" {
		brand = DetectBrand(camera)
	}
	enVal := "false"
	if cfg.Enabled {
		enVal = "true"
	}

	if brand == "hikvision" {
		integrateXML := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<Integrate xmlns="http://www.hikvision.com/ver20/XMLSchema" version="2.0">
  <ONVIF>
    <enable>%s</enable>
  </ONVIF>
</Integrate>`, enVal)

		var lastErr error
		toggled := false
		for _, ep := range []string{"/ISAPI/System/Network/Integrate", "/ISAPI/System/Network/integrate"} {
			res, err := httpauth.Request(ctx, base+ep, httpauth.RequestOptions{
				Method:  "PUT",
				Headers: map[string]string{"Content-Type": "application/xml"},
				Body:    integrateXML,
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
				toggled = true
				break
			}
			lastErr = fmt.Errorf("Hikvision ISAPI HTTP %d", res.StatusCode)
		}
		if !toggled {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, errors.New("Camera Hikvision không hỗ trợ API bật/tắt ONVIF")
		}

		var warnings []string
		if cfg.Enabled && cfg.CreateUser && cfg.OnvifUsername != "" && cfg.OnvifPassword != "" {
			userXML := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<User xmlns="http://www.hikvision.com/ver20/XMLSchema" version="2.0">
  <id>1</id>
  <userName>%s</userName>
  <password>%s</password>
  <userLevel>Administrator</userLevel>
</User>`, EscapeXML(cfg.OnvifUsername), EscapeXML(cfg.OnvifPassword))

			uRes, uErr := httpauth.Request(ctx, base+"/ISAPI/Security/ONVIF/users/1", httpauth.RequestOptions{
				Method:  "PUT",
				Headers: map[string]string{"Content-Type": "application/xml"},
				Body:    userXML,
				Auth:    auth,
				Timeout: 5 * time.Second,
			})
			if uErr != nil || uRes.StatusCode >= 400 {
				// Fallback POST /ISAPI/Security/ONVIF/users
				pRes, pErr := httpauth.Request(ctx, base+"/ISAPI/Security/ONVIF/users", httpauth.RequestOptions{
					Method:  "POST",
					Headers: map[string]string{"Content-Type": "application/xml"},
					Body:    userXML,
					Auth:    auth,
					Timeout: 5 * time.Second,
				})
				if pErr != nil || pRes.StatusCode >= 400 {
					warnings = append(warnings, "chưa tạo được user ONVIF riêng")
				}
			}
		}

		return &ProtocolResult{OK: true, Enabled: cfg.Enabled, Protocol: "Hikvision ISAPI", Warnings: warnings}, nil
	}

	if brand == "dahua" {
		q := BuildDahuaQuery([][2]string{
			{"action", "setConfig"},
			{"Onvif.Enable", enVal},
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
			return nil, fmt.Errorf("HTTP %d: Sai tài khoản/mật khẩu Dahua", res.StatusCode)
		}
		if res.StatusCode >= 400 || !IsDahuaOK(res.Body) {
			return nil, fmt.Errorf("Dahua CGI HTTP %d", res.StatusCode)
		}

		var warnings []string
		if cfg.Enabled && cfg.CreateUser && cfg.OnvifUsername != "" && cfg.OnvifPassword != "" {
			uq := BuildDahuaQuery([][2]string{
				{"action", "addUser"},
				{"user.Name", cfg.OnvifUsername},
				{"user.Password", cfg.OnvifPassword},
				{"user.Group", "admin"},
				{"user.Sharable", "true"},
			})
			uRes, uErr := httpauth.Request(ctx, base+"/cgi-bin/userManager.cgi?"+uq, httpauth.RequestOptions{
				Method:  "GET",
				Auth:    auth,
				Timeout: 5 * time.Second,
			})
			if uErr != nil || uRes.StatusCode >= 400 || !IsDahuaOK(uRes.Body) {
				warnings = append(warnings, "tài khoản ONVIF có thể đã tồn tại")
			}
		}

		return &ProtocolResult{OK: true, Enabled: cfg.Enabled, Protocol: "Dahua CGI", Warnings: warnings}, nil
	}

	return nil, errors.New("Bật/Tắt ONVIF hàng loạt hỗ trợ Hikvision ISAPI / Dahua CGI")
}

// BuildRTSPURLs generates standard vendor Main and Sub RTSP stream URLs.
func BuildRTSPURLs(camera model.Camera, auth *model.Auth) (string, string) {
	brand := camera.ProtocolOverride
	if brand == "" || brand == "auto" {
		brand = DetectBrand(camera)
	}
	rtspPort := 554
	if !slices.Contains(camera.OpenPorts, 554) && slices.Contains(camera.OpenPorts, 8554) {
		rtspPort = 8554
	}
	host := camera.DisplayIP
	if host == "" {
		host = camera.IP
	}
	creds := ""
	if auth != nil && auth.Username != "" {
		creds = url.UserPassword(auth.Username, auth.Password).String() + "@"
	}
	prefix := fmt.Sprintf("rtsp://%s%s:%d", creds, host, rtspPort)

	switch brand {
	case "hikvision":
		return prefix + "/Streaming/Channels/101", prefix + "/Streaming/Channels/102"
	case "dahua":
		return prefix + "/cam/realmonitor?channel=1&subtype=0", prefix + "/cam/realmonitor?channel=1&subtype=1"
	case "uniview":
		return prefix + "/unicast/c1/s0/live", prefix + "/unicast/c1/s1/live"
	default:
		return prefix + "/stream1", prefix + "/stream2"
	}
}

// TestRTSPConnection builds RTSP URLs and performs a lightweight RTSP OPTIONS handshake.
func TestRTSPConnection(ctx context.Context, camera model.Camera, auth *model.Auth) model.RTSPTestResult {
	mainURL, subURL := BuildRTSPURLs(camera, auth)
	// For ONVIF cameras with mediaXAddr, prefer live GetStreamUri when available
	if DetectBrand(camera) == "onvif" && camera.MediaXAddr != "" {
		if uri, err := GetStreamURI(ctx, camera.MediaXAddr, camera.ProfileToken, auth); err == nil && strings.HasPrefix(strings.ToLower(uri), "rtsp://") {
			mainURL = uri
		}
	}

	rtspPort := 554
	if !slices.Contains(camera.OpenPorts, 554) && slices.Contains(camera.OpenPorts, 8554) {
		rtspPort = 8554
	}
	if parsed, err := url.Parse(mainURL); err == nil && parsed.Port() != "" {
		_, _ = fmt.Sscanf(parsed.Port(), "%d", &rtspPort)
	}

	res := model.RTSPTestResult{
		ID:       camera.ID,
		IP:       camera.IP,
		RTSPMain: mainURL,
		RTSPSub:  subURL,
	}

	d := net.Dialer{Timeout: 2500 * time.Millisecond}
	conn, err := d.DialContext(ctx, "tcp4", fmt.Sprintf("%s:%d", camera.IP, rtspPort))
	if err != nil {
		res.Message = fmt.Sprintf("Không kết nối được cổng RTSP %d", rtspPort)
		return res
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	// Strip credentials from request-URI line per RFC 2326
	cleanURI := fmt.Sprintf("rtsp://%s:%d/", camera.IP, rtspPort)
	if parsed, err := url.Parse(mainURL); err == nil {
		parsed.User = nil
		cleanURI = parsed.String()
	}

	req := fmt.Sprintf("OPTIONS %s RTSP/1.0\r\nCSeq: 1\r\nUser-Agent: MyToolCamera\r\n\r\n", cleanURI)
	if _, err := conn.Write([]byte(req)); err != nil {
		res.Message = "Lỗi gửi lệnh RTSP OPTIONS"
		return res
	}

	reader := bufio.NewReader(conn)
	statusLine, err := reader.ReadString('\n')
	if err != nil {
		res.Message = "Cổng RTSP mở nhưng không có phản hồi RTSP"
		return res
	}
	statusLine = strings.TrimSpace(statusLine)
	res.StatusLine = statusLine

	if strings.Contains(statusLine, "200") {
		res.Reachable = true
		res.Message = fmt.Sprintf("RTSP sẵn sàng (cổng %d · %s)", rtspPort, statusLine)
	} else if strings.Contains(statusLine, "401") {
		res.Reachable = true
		res.AuthRequired = true
		res.Message = fmt.Sprintf("RTSP hoạt động (yêu cầu xác thực · cổng %d)", rtspPort)
	} else {
		res.Reachable = strings.HasPrefix(strings.ToUpper(statusLine), "RTSP/")
		res.Message = fmt.Sprintf("Phản hồi RTSP: %s", statusLine)
	}
	return res
}

// BackupCameraConfig reads live configuration XML/text sections from a camera for backup export.
func BackupCameraConfig(ctx context.Context, camera model.Camera, auth *model.Auth) model.CameraBackupEntry {
	base := BaseHTTPURL(camera)
	brand := camera.ProtocolOverride
	if brand == "" || brand == "auto" {
		brand = DetectBrand(camera)
	}
	entry := model.CameraBackupEntry{
		ID:       camera.ID,
		IP:       camera.IP,
		Port:     camera.Port,
		Brand:    camera.Brand,
		Model:    camera.Model,
		Serial:   camera.SerialNumber,
		MAC:      camera.MAC,
		Sections: make(map[string]string),
	}

	fetchSection := func(key, targetURL string) bool {
		res, err := httpauth.Request(ctx, targetURL, httpauth.RequestOptions{
			Method:  "GET",
			Auth:    auth,
			Timeout: 3500 * time.Millisecond,
		})
		if err == nil && res.StatusCode >= 200 && res.StatusCode < 300 && strings.TrimSpace(res.Body) != "" {
			entry.Sections[key] = res.Body
			return true
		}
		return false
	}

	if brand == "hikvision" {
		entry.Protocol = "Hikvision ISAPI"
		fetchSection("deviceInfo", base+"/ISAPI/System/deviceInfo")
		fetchSection("network", base+"/ISAPI/System/Network/interfaces/1")
		fetchSection("mainStream", base+"/ISAPI/Streaming/channels/101")
		fetchSection("subStream", base+"/ISAPI/Streaming/channels/102")
		fetchSection("overlays", base+"/ISAPI/System/Video/inputs/channels/1/overlays")
		fetchSection("time", base+"/ISAPI/System/time")
	} else if brand == "dahua" {
		entry.Protocol = "Dahua CGI"
		fetchSection("network", base+"/cgi-bin/configManager.cgi?action=getConfig&name=Network")
		fetchSection("encode", base+"/cgi-bin/configManager.cgi?action=getConfig&name=Encode")
		fetchSection("osd", base+"/cgi-bin/configManager.cgi?action=getConfig&name=VideoWidget")
	} else {
		entry.Protocol = "ONVIF"
		port := camera.Port
		if port <= 0 {
			port = 80
		}
		xaddr := camera.XAddr
		if xaddr == "" {
			xaddr = fmt.Sprintf("http://%s:%d/onvif/device_service", camera.IP, port)
		}
		if xml, err := SOAPRequest(ctx, xaddr, "<tds:GetDeviceInformation/>", auth, 3500*time.Millisecond); err == nil {
			entry.Sections["deviceInfo"] = xml
		}
		if xml, err := SOAPRequest(ctx, xaddr, "<tds:GetNetworkInterfaces/>", auth, 3500*time.Millisecond); err == nil {
			entry.Sections["network"] = xml
		}
	}

	if len(entry.Sections) > 0 {
		entry.Success = true
		entry.Message = fmt.Sprintf("Đã sao lưu %d mục cấu hình (%s)", len(entry.Sections), entry.Protocol)
	} else {
		entry.Success = false
		entry.Message = "Không đọc được cấu hình (kiểm tra tài khoản/kết nối)"
	}
	return entry
}
