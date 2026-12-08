package batch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"mytoolcamera/internal/model"
	"mytoolcamera/internal/netutil"
	"mytoolcamera/internal/protocol"
	"mytoolcamera/internal/scanner"
)

const batchConcurrency = 10

func cameraID(cam model.Camera) string {
	if cam.ID != "" {
		return cam.ID
	}
	port := cam.Port
	if port <= 0 {
		port = 80
	}
	return fmt.Sprintf("%s:%d", cam.IP, port)
}

func cameraDisplayName(cam model.Camera) string {
	if cam.Name != "" {
		return cam.Name
	}
	if cam.Model != "" {
		return cam.Model
	}
	return cam.IP
}

func resolveAuth(cam model.Camera, globalAuth *model.Auth) *model.Auth {
	if cam.Username != "" {
		return &model.Auth{Username: cam.Username, Password: cam.Password}
	}
	if cam.Password != "" {
		user := "admin"
		if globalAuth != nil && globalAuth.Username != "" {
			user = globalAuth.Username
		}
		return &model.Auth{Username: user, Password: cam.Password}
	}
	if globalAuth != nil && globalAuth.Username != "" {
		return globalAuth
	}
	return nil
}

// BuildBatchIPPlan computes and validates target IPs for a batch of cameras.
func BuildBatchIPPlan(cameras []model.Camera, config model.BatchIPConfig) ([]model.BatchIPPlanItem, error) {
	mode := config.Mode
	if mode == "" {
		mode = "sequential"
	}

	resolvedPrefix := config.PrefixLength
	if config.SubnetMask != "" && netutil.IsValidIP(config.SubnetMask) {
		resolvedPrefix = netutil.MaskToPrefix(config.SubnetMask)
	}
	if resolvedPrefix <= 0 || resolvedPrefix > 32 {
		resolvedPrefix = 24
	}

	allCustom := len(cameras) > 0
	for _, cam := range cameras {
		if strings.TrimSpace(cam.CustomNewIP) == "" {
			allCustom = false
			break
		}
	}

	if !config.DHCP && !allCustom {
		if mode == "preserve_octet" {
			if config.TargetPrefix3 == "" || !netutil.IsValidIP(config.TargetPrefix3+".1") {
				return nil, errors.New("Dải IP đích không hợp lệ")
			}
		} else if !netutil.IsValidIP(config.StartIP) {
			return nil, errors.New("Địa chỉ IP bắt đầu không hợp lệ")
		}
	}

	if config.Gateway != "" && !config.DHCP && !netutil.IsValidIP(config.Gateway) {
		return nil, errors.New("Default Gateway không hợp lệ")
	}
	if config.DNS != "" && !config.DHCP && !netutil.IsValidIP(config.DNS) {
		return nil, errors.New("DNS 1 không hợp lệ")
	}
	if config.DNS2 != "" && !config.DHCP && !netutil.IsValidIP(config.DNS2) {
		return nil, errors.New("DNS 2 không hợp lệ")
	}

	var startInt uint32
	if !config.DHCP && mode != "preserve_octet" && netutil.IsValidIP(config.StartIP) {
		startInt = netutil.IPToUint32(config.StartIP)
	}

	usedIPs := make(map[string]bool)
	plan := make([]model.BatchIPPlanItem, 0, len(cameras))

	for idx, cam := range cameras {
		var newIP string
		if config.DHCP {
			newIP = "DHCP (Tự động)"
		} else if customIP := strings.TrimSpace(cam.CustomNewIP); customIP != "" {
			if !netutil.IsValidIP(customIP) {
				return nil, fmt.Errorf("IP tùy chỉnh không hợp lệ cho camera %s: %s", cam.IP, customIP)
			}
			newIP = customIP
		} else if mode == "preserve_octet" {
			sourceIP := cam.DisplayIP
			if sourceIP == "" {
				sourceIP = cam.IP
			}
			parts := strings.Split(sourceIP, ".")
			lastOctet := fmt.Sprintf("%d", idx+1)
			if len(parts) == 4 && parts[3] != "" {
				lastOctet = parts[3]
			}
			newIP = config.TargetPrefix3 + "." + lastOctet
			if !netutil.IsValidIP(newIP) {
				return nil, fmt.Errorf("Địa chỉ IP đích không hợp lệ cho camera %s: %s", sourceIP, newIP)
			}
		} else {
			newIP = netutil.Uint32ToIP(startInt + uint32(idx))
		}

		dup := false
		if !config.DHCP {
			dup = usedIPs[newIP]
			usedIPs[newIP] = true
		}

		port := cam.Port
		if port <= 0 {
			port = 80
		}
		brand := cam.Brand
		if brand == "" {
			brand = cam.Manufacturer
		}
		if brand == "" {
			brand = cam.DetectedProtocol
		}
		if brand == "" {
			brand = "ONVIF"
		}

		plan = append(plan, model.BatchIPPlanItem{
			ID:           cameraID(cam),
			CurrentIP:    cam.IP,
			Port:         port,
			Name:         cameraDisplayName(cam),
			Brand:        brand,
			NewIP:        newIP,
			PrefixLength: resolvedPrefix,
			Gateway:      config.Gateway,
			DNS:          config.DNS,
			DNS2:         config.DNS2,
			DHCP:         config.DHCP,
			Conflict:     dup,
		})
	}

	return plan, nil
}

// ChangeSingleCameraIP applies IP settings to one camera, respecting protocolOverride.
func ChangeSingleCameraIP(ctx context.Context, cam model.Camera, item model.BatchIPPlanItem, localIP string, globalAuth *model.Auth) (*protocol.ProtocolResult, error) {
	auth := resolveAuth(cam, globalAuth)
	explicit := ""
	if cam.ProtocolOverride != "" && cam.ProtocolOverride != "auto" {
		explicit = cam.ProtocolOverride
	}
	pref := explicit
	if pref == "" {
		pref = protocol.DetectBrand(cam)
	}

	var errs []string

	setParams := protocol.SetNetworkParams{
		InterfaceToken: cam.InterfaceToken,
		IP:             item.NewIP,
		PrefixLength:   item.PrefixLength,
		DHCP:           item.DHCP,
		Gateway:        item.Gateway,
		DNS:            item.DNS,
		DNS2:           item.DNS2,
	}

	tryOnvif := func() (*protocol.ProtocolResult, error) {
		port := cam.Port
		if port <= 0 {
			port = 80
		}
		xaddr := cam.XAddr
		if xaddr == "" {
			xaddr = fmt.Sprintf("http://%s:%d/onvif/device_service", cam.IP, port)
		}
		return protocol.SetNetworkInterfaces(ctx, xaddr, auth, setParams)
	}

	tryHikvision := func() *protocol.ProtocolResult {
		if res, err := protocol.HikvisionSetIP(ctx, cam, auth, setParams); err == nil {
			return res
		} else {
			errs = append(errs, "Hikvision ISAPI: "+err.Error())
		}
		if cam.MAC != "" {
			res, err := protocol.SadpSetIP(ctx, cam, auth, protocol.SadpUpdateParams{
				IP:         item.NewIP,
				SubnetMask: netutil.PrefixToMask(item.PrefixLength),
				Gateway:    item.Gateway,
				DHCP:       item.DHCP,
				LocalIP:    localIP,
			}, 3500*time.Millisecond)
			if err == nil {
				return res
			}
			errs = append(errs, "Hikvision SADP: "+err.Error())
		}
		return nil
	}

	tryDahua := func() *protocol.ProtocolResult {
		res, err := protocol.DahuaSetIP(ctx, cam, auth, setParams)
		if err == nil {
			return res
		}
		errs = append(errs, "Dahua CGI: "+err.Error())
		return nil
	}

	onvifExplicitlyTrue := cam.OnvifSupported != nil && *cam.OnvifSupported
	onvifNotExplicitlyFalse := cam.OnvifSupported == nil || *cam.OnvifSupported

	if explicit == "hikvision" {
		if res := tryHikvision(); res != nil {
			return res, nil
		}
		if onvifExplicitlyTrue {
			if res, err := tryOnvif(); err == nil {
				return res, nil
			} else {
				errs = append(errs, "ONVIF: "+err.Error())
			}
		}
		return nil, errors.New(strings.Join(errs, " | "))
	}

	if explicit == "dahua" {
		if res := tryDahua(); res != nil {
			return res, nil
		}
		if onvifExplicitlyTrue {
			if res, err := tryOnvif(); err == nil {
				return res, nil
			} else {
				errs = append(errs, "ONVIF: "+err.Error())
			}
		}
		return nil, errors.New(strings.Join(errs, " | "))
	}

	if onvifNotExplicitlyFalse {
		if res, err := tryOnvif(); err == nil {
			return res, nil
		} else {
			errs = append(errs, "ONVIF: "+err.Error())
		}
	}

	if pref == "hikvision" || cam.SadpSupported {
		if res := tryHikvision(); res != nil {
			return res, nil
		}
	}

	if pref == "dahua" {
		if res := tryDahua(); res != nil {
			return res, nil
		}
	}

	if len(errs) == 0 {
		return nil, errors.New("Không thể đổi IP camera")
	}
	return nil, errors.New(strings.Join(errs, " | "))
}

// ChangeSingleCameraGateway updates only Default Gateway (preserving IP, mask, DHCP, DNS).
func ChangeSingleCameraGateway(ctx context.Context, cam model.Camera, gateway string, globalAuth *model.Auth) (*protocol.ProtocolResult, error) {
	auth := resolveAuth(cam, globalAuth)
	explicit := ""
	if cam.ProtocolOverride != "" && cam.ProtocolOverride != "auto" {
		explicit = cam.ProtocolOverride
	}
	brand := explicit
	if brand == "" {
		brand = protocol.DetectBrand(cam)
	}
	var errs []string

	if explicit == "hikvision" {
		if res, err := protocol.HikvisionSetGatewayOnly(ctx, cam, auth, gateway); err == nil {
			return res, nil
		} else {
			errs = append(errs, "Hikvision ISAPI: "+err.Error())
		}
	} else if explicit == "dahua" {
		if res, err := protocol.DahuaSetGatewayOnly(ctx, cam, auth, gateway); err == nil {
			return res, nil
		} else {
			errs = append(errs, "Dahua CGI: "+err.Error())
		}
	}

	if cam.OnvifSupported == nil || *cam.OnvifSupported {
		port := cam.Port
		if port <= 0 {
			port = 80
		}
		xaddr := cam.XAddr
		if xaddr == "" {
			xaddr = fmt.Sprintf("http://%s:%d/onvif/device_service", cam.IP, port)
		}
		if res, err := protocol.SetNetworkDefaultGateway(ctx, xaddr, auth, gateway); err == nil {
			return res, nil
		} else {
			errs = append(errs, "ONVIF: "+err.Error())
		}
	}

	if brand == "hikvision" && explicit != "hikvision" {
		if res, err := protocol.HikvisionSetGatewayOnly(ctx, cam, auth, gateway); err == nil {
			return res, nil
		} else {
			errs = append(errs, "Hikvision ISAPI: "+err.Error())
		}
	}

	if brand == "dahua" && explicit != "dahua" {
		if res, err := protocol.DahuaSetGatewayOnly(ctx, cam, auth, gateway); err == nil {
			return res, nil
		} else {
			errs = append(errs, "Dahua CGI: "+err.Error())
		}
	}

	if len(errs) == 0 {
		return nil, errors.New("Không thể đổi Gateway camera")
	}
	return nil, errors.New(strings.Join(errs, " | "))
}

// ToggleSingleCameraTracking enables or disables Auto-Tracking on one camera.
func ToggleSingleCameraTracking(ctx context.Context, cam model.Camera, enabled bool, globalAuth *model.Auth) (*protocol.ProtocolResult, error) {
	if cam.CameraType == "fixed" {
		return nil, errors.New("Không thể bật/tắt tracking PTZ trên mắt camera cố định")
	}
	auth := resolveAuth(cam, globalAuth)
	if auth == nil || auth.Username == "" {
		return nil, errors.New("Cần nhập tài khoản camera trước khi thay đổi tracking")
	}
	brand := cam.ProtocolOverride
	if brand == "" || brand == "auto" {
		brand = protocol.DetectBrand(cam)
	}

	if brand == "hikvision" {
		res, err := protocol.HikvisionSetTracking(ctx, cam, auth, enabled)
		if err != nil {
			return nil, fmt.Errorf("Hikvision ISAPI: %w", err)
		}
		return res, nil
	}
	if brand == "dahua" {
		res, err := protocol.DahuaSetTracking(ctx, cam, auth, enabled)
		if err != nil {
			return nil, fmt.Errorf("Dahua CGI: %w", err)
		}
		return res, nil
	}

	onvifOK := cam.OnvifSupported != nil && *cam.OnvifSupported
	if !onvifOK || cam.PTZXAddr == "" {
		return nil, errors.New("Chưa xác nhận dịch vụ ONVIF PTZ; chọn đúng hãng/giao thức hoặc quét lại thông tin camera")
	}
	res, err := protocol.SetTrackingOnvif(ctx, cam, auth, enabled)
	if err != nil {
		return nil, fmt.Errorf("ONVIF PTZ: %w", err)
	}
	return res, nil
}

// ApplyBatchIP validates no target IP conflicts and applies IP config across cameras.
func ApplyBatchIP(ctx context.Context, cameras []model.Camera, config model.BatchIPConfig, globalAuth *model.Auth) ([]model.BatchIPResult, error) {
	plan, err := BuildBatchIPPlan(cameras, config)
	if err != nil {
		return nil, err
	}

	var dupIPs []string
	seenDup := make(map[string]bool)
	for _, item := range plan {
		if item.Conflict && !seenDup[item.NewIP] {
			seenDup[item.NewIP] = true
			dupIPs = append(dupIPs, item.NewIP)
		}
	}
	if len(dupIPs) > 0 {
		return nil, fmt.Errorf("Phát hiện trùng địa chỉ IP đích: %s. Vui lòng kiểm tra lại dải IP.", strings.Join(dupIPs, ", "))
	}

	results := scanner.RunWithConcurrency(ctx, plan, batchConcurrency, func(cctx context.Context, item model.BatchIPPlanItem, idx int) model.BatchIPResult {
		cam := cameras[idx]
		res, err := ChangeSingleCameraIP(cctx, cam, item, config.LocalIP, globalAuth)
		if err != nil {
			return model.BatchIPResult{
				ID:        item.ID,
				CurrentIP: item.CurrentIP,
				NewIP:     item.NewIP,
				Success:   false,
				Message:   err.Error(),
			}
		}
		msg := fmt.Sprintf("Đã đổi sang %s/%d (%s)", item.NewIP, item.PrefixLength, res.Protocol)
		if item.DHCP {
			msg = fmt.Sprintf("Đã chuyển sang DHCP (%s)", res.Protocol)
		}
		if len(res.Warnings) > 0 {
			msg += " · Cảnh báo: " + strings.Join(res.Warnings, "; ")
		}
		return model.BatchIPResult{
			ID:           item.ID,
			CurrentIP:    item.CurrentIP,
			NewIP:        item.NewIP,
			PrefixLength: item.PrefixLength,
			Gateway:      item.Gateway,
			DHCP:         item.DHCP,
			Success:      true,
			Protocol:     res.Protocol,
			RebootNeeded: res.RebootNeeded,
			Message:      msg,
		}
	})

	return results, nil
}

// ApplyBatchGateway updates only Default Gateway across selected cameras.
func ApplyBatchGateway(ctx context.Context, cameras []model.Camera, gateway string, globalAuth *model.Auth) ([]model.BatchGatewayResult, error) {
	if !netutil.IsValidIP(gateway) {
		return nil, errors.New("Gateway mới không hợp lệ")
	}
	results := scanner.RunWithConcurrency(ctx, cameras, batchConcurrency, func(cctx context.Context, cam model.Camera, _ int) model.BatchGatewayResult {
		id := cameraID(cam)
		res, err := ChangeSingleCameraGateway(cctx, cam, gateway, globalAuth)
		if err != nil {
			return model.BatchGatewayResult{
				ID:        id,
				CurrentIP: cam.IP,
				Gateway:   gateway,
				Success:   false,
				Message:   err.Error(),
			}
		}
		return model.BatchGatewayResult{
			ID:        id,
			CurrentIP: cam.IP,
			Gateway:   gateway,
			Success:   true,
			Protocol:  res.Protocol,
			Message:   fmt.Sprintf("Đã đổi Gateway → %s (%s)", gateway, res.Protocol),
		}
	})
	return results, nil
}

// ApplyBatchTracking enables or disables Auto-Tracking across cameras.
func ApplyBatchTracking(ctx context.Context, cameras []model.Camera, enabled bool, globalAuth *model.Auth) []model.BatchTrackingResult {
	return scanner.RunWithConcurrency(ctx, cameras, batchConcurrency, func(cctx context.Context, cam model.Camera, _ int) model.BatchTrackingResult {
		id := cameraID(cam)
		res, err := ToggleSingleCameraTracking(cctx, cam, enabled, globalAuth)
		if err != nil {
			return model.BatchTrackingResult{
				ID:      id,
				IP:      cam.IP,
				Name:    cameraDisplayName(cam),
				Success: false,
				Enabled: nil,
				Message: err.Error(),
			}
		}
		action := "Đã TẮT"
		if enabled {
			action = "Đã BẬT"
		}
		return model.BatchTrackingResult{
			ID:       id,
			IP:       cam.IP,
			Name:     cameraDisplayName(cam),
			Success:  true,
			Enabled:  model.BoolPtr(enabled),
			Protocol: res.Protocol,
			Message:  fmt.Sprintf("%s Tracking (%s)", action, res.Protocol),
		}
	})
}

// ApplyBatchTrackingStatus reads tracking status for every camera safely.
func ApplyBatchTrackingStatus(ctx context.Context, cameras []model.Camera, globalAuth *model.Auth) []model.BatchTrackingStatusResult {
	return scanner.RunWithConcurrency(ctx, cameras, batchConcurrency, func(cctx context.Context, cam model.Camera, _ int) model.BatchTrackingStatusResult {
		id := cameraID(cam)
		auth := resolveAuth(cam, globalAuth)
		res := protocol.GetCameraTrackingStatus(cctx, cam, auth)

		var enabledPtr *bool
		if res.Supported {
			enabledPtr = model.BoolPtr(res.Enabled)
		}
		state := res.State
		if state == "" {
			if res.Supported {
				if res.Enabled {
					state = "enabled"
				} else {
					state = "disabled"
				}
			} else {
				state = "unknown"
			}
		}
		return model.BatchTrackingStatusResult{
			ID:         id,
			IP:         cam.IP,
			Supported:  res.Supported,
			Enabled:    enabledPtr,
			State:      state,
			Reason:     res.Reason,
			Protocol:   res.Protocol,
			DeviceInfo: res.DeviceInfo,
		}
	})
}

// ApplyBatchPassword updates passwords sequentially with optional delay between cameras.
func ApplyBatchPassword(ctx context.Context, cameras []model.Camera, cfg model.PasswordConfig, globalAuth *model.Auth) ([]model.SimpleBatchResult, error) {
	if cfg.NewPassword == "" {
		return nil, errors.New("Vui lòng nhập mật khẩu mới")
	}
	results := make([]model.SimpleBatchResult, 0, len(cameras))
	for i, cam := range cameras {
		id := cameraID(cam)
		auth := resolveAuth(cam, globalAuth)
		res, err := protocol.SetCameraPassword(ctx, cam, auth, cfg.NewPassword)
		if err != nil {
			results = append(results, model.SimpleBatchResult{ID: id, IP: cam.IP, Success: false, Message: err.Error()})
		} else {
			results = append(results, model.SimpleBatchResult{ID: id, IP: cam.IP, Success: true, Message: fmt.Sprintf("Đã đổi mật khẩu (%s)", res.Protocol)})
		}
		if cfg.DelaySeconds > 0 && i < len(cameras)-1 {
			select {
			case <-time.After(time.Duration(cfg.DelaySeconds * float64(time.Second))):
			case <-ctx.Done():
				return results, ctx.Err()
			}
		}
	}
	return results, nil
}

func formatGMTLabel(offset int) string {
	if offset >= 0 {
		return fmt.Sprintf("GMT+%d", offset)
	}
	return fmt.Sprintf("GMT%d", offset)
}

// ApplyBatchTimeSync syncs manual time & timezone across cameras.
func ApplyBatchTimeSync(ctx context.Context, cameras []model.Camera, cfg model.TimeSyncConfig, globalAuth *model.Auth) []model.SimpleBatchResult {
	offset := 7
	if cfg.GMTOffset != nil {
		offset = *cfg.GMTOffset
	}
	iso := cfg.LocalISO
	if iso == "" {
		iso = time.Now().UTC().Add(time.Duration(offset) * time.Hour).Format("2006-01-02T15:04:05")
	}
	gmtLabel := formatGMTLabel(offset)

	return scanner.RunWithConcurrency(ctx, cameras, batchConcurrency, func(cctx context.Context, cam model.Camera, _ int) model.SimpleBatchResult {
		id := cameraID(cam)
		auth := resolveAuth(cam, globalAuth)
		res, err := protocol.SyncCameraTime(cctx, cam, auth, offset, iso)
		if err != nil {
			return model.SimpleBatchResult{ID: id, IP: cam.IP, Success: false, Message: err.Error()}
		}
		return model.SimpleBatchResult{ID: id, IP: cam.IP, Success: true, Message: fmt.Sprintf("Đã đồng bộ giờ %s (%s)", gmtLabel, res.Protocol)}
	})
}

// ApplyBatchVideo updates FPS/Bitrate/I-frame/Codec and motion settings across cameras.
func ApplyBatchVideo(ctx context.Context, cameras []model.Camera, cfg model.VideoConfig, globalAuth *model.Auth) []model.SimpleBatchResult {
	return scanner.RunWithConcurrency(ctx, cameras, batchConcurrency, func(cctx context.Context, cam model.Camera, _ int) model.SimpleBatchResult {
		id := cameraID(cam)
		auth := resolveAuth(cam, globalAuth)
		res, err := protocol.SetCameraVideoConfig(cctx, cam, auth, cfg)
		if err != nil {
			return model.SimpleBatchResult{ID: id, IP: cam.IP, Success: false, Message: err.Error()}
		}
		return model.SimpleBatchResult{ID: id, IP: cam.IP, Success: true, Message: fmt.Sprintf("Đã cập nhật FPS/Bitrate (%s)", res.Protocol)}
	})
}

// ApplyBatchOsd updates OSD channel names across cameras.
func ApplyBatchOsd(ctx context.Context, cameras []model.Camera, cfg model.OsdConfig, globalAuth *model.Auth) []model.SimpleBatchResult {
	enableDisplay := true
	if cfg.EnableDisplay != nil {
		enableDisplay = *cfg.EnableDisplay
	}
	return scanner.RunWithConcurrency(ctx, cameras, batchConcurrency, func(cctx context.Context, cam model.Camera, _ int) model.SimpleBatchResult {
		id := cameraID(cam)
		auth := resolveAuth(cam, globalAuth)
		chName := cam.NewOsdName
		if chName == "" {
			chName = cam.OsdName
		}
		if chName == "" {
			chName = cam.Name
		}
		if chName == "" {
			chName = cam.IP
		}
		res, err := protocol.SetCameraOsd(cctx, cam, auth, chName, enableDisplay)
		if err != nil {
			return model.SimpleBatchResult{ID: id, IP: cam.IP, Success: false, Message: err.Error()}
		}
		return model.SimpleBatchResult{
			ID:          id,
			IP:          cam.IP,
			Success:     true,
			ChannelName: chName,
			Message:     fmt.Sprintf(`Đã đặt OSD "%s" (%s)`, chName, res.Protocol),
		}
	})
}

// ApplyBatchReboot triggers a reboot across selected cameras.
func ApplyBatchReboot(ctx context.Context, cameras []model.Camera, globalAuth *model.Auth) []model.SimpleBatchResult {
	return scanner.RunWithConcurrency(ctx, cameras, batchConcurrency, func(cctx context.Context, cam model.Camera, _ int) model.SimpleBatchResult {
		id := cameraID(cam)
		auth := resolveAuth(cam, globalAuth)
		res, err := protocol.RebootCamera(cctx, cam, auth)
		if err != nil {
			return model.SimpleBatchResult{ID: id, IP: cam.IP, Success: false, Message: err.Error()}
		}
		return model.SimpleBatchResult{
			ID:       id,
			IP:       cam.IP,
			Success:  true,
			Protocol: res.Protocol,
			Message:  fmt.Sprintf("Đã gửi lệnh khởi động lại (%s)", res.Protocol),
		}
	})
}

// ApplyBatchPing checks TCP reachability and response latency for each camera.
func ApplyBatchPing(ctx context.Context, cameras []model.Camera) []model.PingResult {
	return scanner.RunWithConcurrency(ctx, cameras, 24, func(cctx context.Context, cam model.Camera, _ int) model.PingResult {
		id := cameraID(cam)
		portsToTry := []int{}
		if cam.HTTPPort > 0 {
			portsToTry = append(portsToTry, cam.HTTPPort)
		} else if cam.Port > 0 {
			portsToTry = append(portsToTry, cam.Port)
		} else {
			portsToTry = append(portsToTry, 80)
		}
		for _, fallback := range []int{554, 8000, 37777} {
			if portsToTry[0] != fallback {
				portsToTry = append(portsToTry, fallback)
			}
		}

		for _, p := range portsToTry {
			start := time.Now()
			if scanner.CheckTCPPort(cctx, cam.IP, p, 900*time.Millisecond) {
				ms := int(time.Since(start).Milliseconds())
				if ms < 1 {
					ms = 1
				}
				return model.PingResult{
					ID:        id,
					IP:        cam.IP,
					Online:    true,
					LatencyMs: ms,
					Port:      p,
					Message:   fmt.Sprintf("Online · %dms (cổng %d)", ms, p),
				}
			}
		}

		return model.PingResult{
			ID:      id,
			IP:      cam.IP,
			Online:  false,
			Message: "Offline · không phản hồi",
		}
	})
}

// ApplyBatchActivate activates factory-new cameras in batch.
func ApplyBatchActivate(ctx context.Context, cameras []model.Camera, cfg model.ActivateConfig) ([]model.SimpleBatchResult, error) {
	if strings.TrimSpace(cfg.Password) == "" {
		return nil, errors.New("Vui lòng nhập mật khẩu kích hoạt")
	}
	results := scanner.RunWithConcurrency(ctx, cameras, batchConcurrency, func(cctx context.Context, cam model.Camera, _ int) model.SimpleBatchResult {
		id := cameraID(cam)
		res, err := protocol.ActivateCamera(cctx, cam, cfg.Password, cfg.LocalIP)
		if err != nil {
			return model.SimpleBatchResult{ID: id, IP: cam.IP, Success: false, Message: err.Error()}
		}
		return model.SimpleBatchResult{
			ID:       id,
			IP:       cam.IP,
			Success:  true,
			Protocol: res.Protocol,
			Message:  fmt.Sprintf("Đã kích hoạt thành công (%s)", res.Protocol),
		}
	})
	return results, nil
}

// ApplyBatchOnvif toggles ONVIF integration and optionally creates an ONVIF user.
func ApplyBatchOnvif(ctx context.Context, cameras []model.Camera, cfg model.OnvifConfig, globalAuth *model.Auth) []model.SimpleBatchResult {
	return scanner.RunWithConcurrency(ctx, cameras, batchConcurrency, func(cctx context.Context, cam model.Camera, _ int) model.SimpleBatchResult {
		id := cameraID(cam)
		auth := resolveAuth(cam, globalAuth)
		res, err := protocol.ConfigureCameraOnvif(cctx, cam, auth, cfg)
		if err != nil {
			return model.SimpleBatchResult{ID: id, IP: cam.IP, Success: false, Message: err.Error()}
		}
		action := "Đã TẮT ONVIF"
		if cfg.Enabled {
			action = "Đã BẬT ONVIF"
			if cfg.CreateUser && cfg.OnvifUsername != "" {
				action += fmt.Sprintf(" + user %s", cfg.OnvifUsername)
			}
		}
		msg := fmt.Sprintf("%s (%s)", action, res.Protocol)
		if len(res.Warnings) > 0 {
			msg += " · Lưu ý: " + strings.Join(res.Warnings, "; ")
		}
		return model.SimpleBatchResult{
			ID:       id,
			IP:       cam.IP,
			Success:  true,
			Protocol: res.Protocol,
			Message:  msg,
		}
	})
}

// ApplyBatchRTSPTest builds RTSP URLs and tests RTSP reachability across selected cameras.
func ApplyBatchRTSPTest(ctx context.Context, cameras []model.Camera, globalAuth *model.Auth) []model.RTSPTestResult {
	return scanner.RunWithConcurrency(ctx, cameras, batchConcurrency, func(cctx context.Context, cam model.Camera, _ int) model.RTSPTestResult {
		auth := resolveAuth(cam, globalAuth)
		res := protocol.TestRTSPConnection(cctx, cam, auth)
		if res.ID == "" {
			res.ID = cameraID(cam)
		}
		return res
	})
}

// ApplyBatchBackup exports live configuration snippets from selected cameras.
func ApplyBatchBackup(ctx context.Context, cameras []model.Camera, globalAuth *model.Auth) []model.CameraBackupEntry {
	return scanner.RunWithConcurrency(ctx, cameras, batchConcurrency, func(cctx context.Context, cam model.Camera, _ int) model.CameraBackupEntry {
		auth := resolveAuth(cam, globalAuth)
		entry := protocol.BackupCameraConfig(cctx, cam, auth)
		if entry.ID == "" {
			entry.ID = cameraID(cam)
		}
		return entry
	})
}

// GetCameraSnapshot resolves per-camera credentials and fetches a live snapshot image.
func GetCameraSnapshot(ctx context.Context, cam model.Camera, globalAuth *model.Auth) ([]byte, string, error) {
	auth := resolveAuth(cam, globalAuth)
	return protocol.GetCameraSnapshot(ctx, cam, auth)
}

// ApplyBatchMotionStatus reads live Motion Detection status across selected cameras.
func ApplyBatchMotionStatus(ctx context.Context, cameras []model.Camera, globalAuth *model.Auth) []model.BatchMotionStatusResult {
	return scanner.RunWithConcurrency(ctx, cameras, batchConcurrency, func(cctx context.Context, cam model.Camera, _ int) model.BatchMotionStatusResult {
		id := cameraID(cam)
		auth := resolveAuth(cam, globalAuth)
		res := protocol.GetCameraMotionStatus(cctx, cam, auth)
		var enPtr *bool
		if res.Supported {
			enPtr = model.BoolPtr(res.Enabled)
		}
		state := res.State
		if state == "" {
			if res.Supported {
				if res.Enabled {
					state = "enabled"
				} else {
					state = "disabled"
				}
			} else {
				state = "unknown"
			}
		}
		return model.BatchMotionStatusResult{
			ID:              id,
			IP:              cam.IP,
			Supported:       res.Supported,
			Enabled:         enPtr,
			DynamicAnalysis: res.DynamicAnalysis,
			Sensitivity:     res.Sensitivity,
			State:           state,
			Reason:          res.Reason,
			Protocol:        res.Protocol,
		}
	})
}

// ApplyBatchMotion toggles Motion Detection (and optional sensitivity/Dynamic Analysis) across cameras.
func ApplyBatchMotion(ctx context.Context, cameras []model.Camera, cfg model.MotionConfig, globalAuth *model.Auth) []model.BatchMotionResult {
	return scanner.RunWithConcurrency(ctx, cameras, batchConcurrency, func(cctx context.Context, cam model.Camera, _ int) model.BatchMotionResult {
		id := cameraID(cam)
		auth := resolveAuth(cam, globalAuth)
		res, err := protocol.SetCameraMotion(cctx, cam, auth, cfg)
		if err != nil {
			return model.BatchMotionResult{
				ID:      id,
				IP:      cam.IP,
				Name:    cameraDisplayName(cam),
				Success: false,
				Enabled: nil,
				Message: err.Error(),
			}
		}
		action := "Đã TẮT Motion Detection"
		if cfg.Enabled {
			action = "Đã BẬT Motion Detection"
		}
		if cfg.Sensitivity != nil {
			action += fmt.Sprintf(" (Độ nhạy %d)", *cfg.Sensitivity)
		}
		return model.BatchMotionResult{
			ID:              id,
			IP:              cam.IP,
			Name:            cameraDisplayName(cam),
			Success:         true,
			Enabled:         model.BoolPtr(cfg.Enabled),
			DynamicAnalysis: cfg.DynamicAnalysis,
			Sensitivity:     cfg.Sensitivity,
			Protocol:        res.Protocol,
			Message:         fmt.Sprintf("%s (%s)", action, res.Protocol),
		}
	})
}
