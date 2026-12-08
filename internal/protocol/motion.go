package protocol

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"mytoolcamera/internal/httpauth"
	"mytoolcamera/internal/model"
)

var (
	dahuaMotionEnableRe = regexp.MustCompile(`(?i)MotionDetect\[0\]\.Enable=\s*(true|false)`)
	dahuaMotionSensRe   = regexp.MustCompile(`(?i)MotionDetect\[0\]\.MotionDetectWindow\[0\]\.Sensitive=\s*(\d+)`)
	dahuaDynEnableRe    = regexp.MustCompile(`(?i)VideoAnalyseGlobal\[0\]\.Enable=\s*(true|false)`)
)

// MotionStatusResult describes live Motion Detection status on a camera.
type MotionStatusResult struct {
	Supported       bool
	Enabled         bool
	DynamicAnalysis *bool
	Sensitivity     *int
	State           string
	Reason          string
	Protocol        string
}

// GetCameraMotionStatus reads current Motion Detection status from Hikvision ISAPI or Dahua CGI.
func GetCameraMotionStatus(ctx context.Context, camera model.Camera, auth *model.Auth) MotionStatusResult {
	if auth == nil || auth.Username == "" {
		return MotionStatusResult{
			Supported: false,
			State:     "unknown",
			Reason:    "Cần nhập tài khoản camera để đọc trạng thái Motion Detection",
		}
	}

	base := BaseHTTPURL(camera)
	brand := camera.ProtocolOverride
	if brand == "" || brand == "auto" {
		brand = DetectBrand(camera)
	}

	if brand == "hikvision" {
		res, err := httpauth.Request(ctx, base+"/ISAPI/System/Video/inputs/channels/1/motionDetection", httpauth.RequestOptions{
			Method:  "GET",
			Auth:    auth,
			Timeout: 3500 * time.Millisecond,
		})
		if err != nil {
			return MotionStatusResult{Supported: false, State: "unknown", Reason: err.Error()}
		}
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return MotionStatusResult{Supported: false, State: "unknown", Reason: fmt.Sprintf("HTTP %d: Sai tài khoản/mật khẩu Hikvision", res.StatusCode)}
		}
		if res.StatusCode == 404 {
			return MotionStatusResult{Supported: false, State: "unsupported", Reason: "Hikvision ISAPI trả HTTP 404 cho API Motion Detection"}
		}
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			enVal := strings.ToLower(ExtractTag(res.Body, "enabled"))
			if enVal == "true" || enVal == "false" {
				enabled := enVal == "true"
				state := "disabled"
				if enabled {
					state = "enabled"
				}
				var dynPtr *bool
				hlVal := strings.ToLower(ExtractTag(res.Body, "enableHighlight"))
				if hlVal == "true" || hlVal == "false" {
					dynPtr = model.BoolPtr(hlVal == "true")
				}
				var sensPtr *int
				if sStr := ExtractTag(res.Body, "sensitivityLevel"); sStr != "" {
					if sVal, err := strconv.Atoi(sStr); err == nil {
						sensPtr = model.IntPtr(sVal)
					}
				}
				return MotionStatusResult{
					Supported:       true,
					Enabled:         enabled,
					DynamicAnalysis: dynPtr,
					Sensitivity:     sensPtr,
					State:           state,
					Protocol:        "Hikvision ISAPI",
				}
			}
		}
		return MotionStatusResult{
			Supported: false,
			State:     "unsupported",
			Reason:    fmt.Sprintf("Hikvision ISAPI phản hồi HTTP %d nhưng không có dữ liệu Motion Detection", res.StatusCode),
		}
	}

	if brand == "dahua" {
		res, err := httpauth.Request(ctx, base+"/cgi-bin/configManager.cgi?action=getConfig&name=MotionDetect", httpauth.RequestOptions{
			Method:  "GET",
			Auth:    auth,
			Timeout: 3500 * time.Millisecond,
		})
		if err != nil {
			return MotionStatusResult{Supported: false, State: "unknown", Reason: err.Error()}
		}
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return MotionStatusResult{Supported: false, State: "unknown", Reason: fmt.Sprintf("HTTP %d: Sai tài khoản/mật khẩu Dahua", res.StatusCode)}
		}
		if res.StatusCode == 404 {
			return MotionStatusResult{Supported: false, State: "unsupported", Reason: "Dahua CGI trả HTTP 404 cho API MotionDetect"}
		}
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			if m := dahuaMotionEnableRe.FindStringSubmatch(res.Body); len(m) >= 2 {
				enabled := strings.EqualFold(m[1], "true")
				state := "disabled"
				if enabled {
					state = "enabled"
				}
				var sensPtr *int
				if sm := dahuaMotionSensRe.FindStringSubmatch(res.Body); len(sm) >= 2 {
					if sVal, err := strconv.Atoi(sm[1]); err == nil {
						sensPtr = model.IntPtr(sVal)
					}
				}
				var dynPtr *bool
				if dynRes, derr := httpauth.Request(ctx, base+"/cgi-bin/configManager.cgi?action=getConfig&name=VideoAnalyseGlobal", httpauth.RequestOptions{
					Method:  "GET",
					Auth:    auth,
					Timeout: 2000 * time.Millisecond,
				}); derr == nil && dynRes.StatusCode >= 200 && dynRes.StatusCode < 300 {
					if dm := dahuaDynEnableRe.FindStringSubmatch(dynRes.Body); len(dm) >= 2 {
						dynPtr = model.BoolPtr(strings.EqualFold(dm[1], "true"))
					}
				}
				return MotionStatusResult{
					Supported:       true,
					Enabled:         enabled,
					DynamicAnalysis: dynPtr,
					Sensitivity:     sensPtr,
					State:           state,
					Protocol:        "Dahua CGI",
				}
			}
		}
		return MotionStatusResult{
			Supported: false,
			State:     "unsupported",
			Reason:    fmt.Sprintf("Dahua CGI phản hồi HTTP %d nhưng không đọc được MotionDetect", res.StatusCode),
		}
	}

	return MotionStatusResult{
		Supported: false,
		State:     "unsupported",
		Reason:    fmt.Sprintf("Đọc/Bật/Tắt Motion Detection hỗ trợ Hikvision ISAPI và Dahua CGI (hiện đang là %s)", brand),
	}
}

// SetCameraMotion enables or disables Motion Detection (plus optional sensitivity and Dynamic Analysis).
func SetCameraMotion(ctx context.Context, camera model.Camera, auth *model.Auth, cfg model.MotionConfig) (*ProtocolResult, error) {
	if auth == nil || auth.Username == "" {
		return nil, errors.New("Cần nhập tài khoản camera trước khi thay đổi Motion Detection")
	}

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
		mdURL := base + "/ISAPI/System/Video/inputs/channels/1/motionDetection"
		body := ""

		if getRes, err := httpauth.Request(ctx, mdURL, httpauth.RequestOptions{
			Method:  "GET",
			Auth:    auth,
			Timeout: 3000 * time.Millisecond,
		}); err == nil {
			if getRes.StatusCode == 401 || getRes.StatusCode == 403 {
				return nil, fmt.Errorf("HTTP %d: Sai tài khoản/mật khẩu Hikvision", getRes.StatusCode)
			}
			if getRes.StatusCode >= 200 && getRes.StatusCode < 300 && hikMotionDetectRe.MatchString(getRes.Body) {
				patched := patchXMLTag(getRes.Body, "enabled", enVal)
				if cfg.DynamicAnalysis != nil {
					hlVal := "false"
					if *cfg.DynamicAnalysis {
						hlVal = "true"
					}
					patched = patchXMLTag(patched, "enableHighlight", hlVal)
				}
				if cfg.Sensitivity != nil {
					s := *cfg.Sensitivity
					if s < 0 {
						s = 0
					}
					if s > 100 {
						s = 100
					}
					patched = patchXMLTag(patched, "sensitivityLevel", strconv.Itoa(s))
				}
				body = patched
			}
		}

		if body == "" {
			var sb strings.Builder
			sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
			sb.WriteString(`<MotionDetection xmlns="http://www.hikvision.com/ver20/XMLSchema" version="2.0">` + "\n")
			sb.WriteString(fmt.Sprintf("  <enabled>%s</enabled>\n", enVal))
			if cfg.DynamicAnalysis != nil {
				hlVal := "false"
				if *cfg.DynamicAnalysis {
					hlVal = "true"
				}
				sb.WriteString(fmt.Sprintf("  <enableHighlight>%s</enableHighlight>\n", hlVal))
			}
			if cfg.Sensitivity != nil {
				s := *cfg.Sensitivity
				if s < 0 {
					s = 0
				}
				if s > 100 {
					s = 100
				}
				sb.WriteString(fmt.Sprintf("  <MotionDetectionLayout><sensitivityLevel>%d</sensitivityLevel></MotionDetectionLayout>\n", s))
			}
			sb.WriteString(`</MotionDetection>`)
			body = sb.String()
		}

		res, err := httpauth.Request(ctx, mdURL, httpauth.RequestOptions{
			Method:  "PUT",
			Headers: map[string]string{"Content-Type": "application/xml"},
			Body:    body,
			Auth:    auth,
			Timeout: 5 * time.Second,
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
		return &ProtocolResult{OK: true, Enabled: cfg.Enabled, Protocol: "Hikvision ISAPI"}, nil
	}

	if brand == "dahua" {
		pairs := [][2]string{
			{"action", "setConfig"},
			{"MotionDetect[0].Enable", enVal},
		}
		if cfg.Sensitivity != nil {
			s := *cfg.Sensitivity
			if s < 0 {
				s = 0
			}
			if s > 100 {
				s = 100
			}
			pairs = append(pairs, [2]string{"MotionDetect[0].MotionDetectWindow[0].Sensitive", strconv.Itoa(s)})
		}
		if cfg.DynamicAnalysis != nil {
			dynVal := "false"
			if *cfg.DynamicAnalysis {
				dynVal = "true"
			}
			pairs = append(pairs, [2]string{"VideoAnalyseGlobal[0].Enable", dynVal})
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
			return nil, fmt.Errorf("HTTP %d: Sai tài khoản/mật khẩu Dahua", res.StatusCode)
		}
		if res.StatusCode >= 400 || !IsDahuaOK(res.Body) {
			return nil, fmt.Errorf("Dahua CGI HTTP %d", res.StatusCode)
		}
		return &ProtocolResult{OK: true, Enabled: cfg.Enabled, Protocol: "Dahua CGI"}, nil
	}

	return nil, errors.New("Bật/Tắt Motion Detection hỗ trợ Hikvision ISAPI và Dahua CGI")
}
