package scanner

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mytoolcamera/internal/httpauth"
	"mytoolcamera/internal/model"
	"mytoolcamera/internal/netutil"
	"mytoolcamera/internal/protocol"
)

var (
	CommonCameraPorts   = []int{80, 81, 554, 8000, 8080, 8081, 8554, 8899, 37777, 34567}
	HTTPPorts           = []int{80, 81, 8080, 8081}
	dedicatedCamPorts   = []int{554, 8000, 8554, 8899, 37777, 34567}
	cameraVendorPattern = regexp.MustCompile(`(?i)hikvision|dahua|uniview|axis|hanwha|samsung|amcrest|reolink|vivotek|acti|tiandy`)
	cameraBannerPattern = regexp.MustCompile(`(?i)hikvision|dahua|onvif|ip[\s_-]?cam|network video|netcam|uniview|axis|tiandy|reolink|amcrest|hanwha|vivotek|webs|app-webs|realm.{0,30}(camera|ipc|nvr|dvr)`)
	ptzModelPattern     = regexp.MustCompile(`(?i)\bptz\b`)
)

// ScanOptions configures LAN camera discovery.
type ScanOptions struct {
	LocalIP          string
	SubnetIP         string
	PrefixLength     int
	StartHost        int
	EndHost          int
	EnablePortScan   bool
	Ports            []int
	HTTPPortOverride int
	Auth             *model.Auth
	OnProgress       func(model.ScanProgress)
}

// ResolveHTTPPort chooses the best HTTP port from open ports without inferring proprietary ports.
func ResolveHTTPPort(openPorts []int, requestedPort int) int {
	if requestedPort > 0 && requestedPort <= 65535 && slices.Contains(openPorts, requestedPort) {
		return requestedPort
	}
	for _, p := range openPorts {
		if slices.Contains(HTTPPorts, p) {
			return p
		}
	}
	return 80
}

// CheckTCPPort tests whether a TCP port is reachable within timeout.
func CheckTCPPort(ctx context.Context, ip string, port int, timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = 450 * time.Millisecond
	}
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp4", fmt.Sprintf("%s:%d", ip, port))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// RunWithConcurrency executes fn over items with bounded concurrency and preserves output order.
func RunWithConcurrency[T any, R any](ctx context.Context, items []T, concurrency int, fn func(context.Context, T, int) R) []R {
	if len(items) == 0 {
		return []R{}
	}
	if concurrency <= 0 {
		concurrency = 1
	}
	if concurrency > len(items) {
		concurrency = len(items)
	}

	results := make([]R, len(items))
	var nextIdx int64 = -1
	var wg sync.WaitGroup

	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(atomic.AddInt64(&nextIdx, 1))
				if i >= len(items) {
					return
				}
				results[i] = fn(ctx, items[i], i)
			}
		}()
	}
	wg.Wait()
	return results
}

type httpBanner struct {
	Server     string
	WWWAuth    string
	StatusCode int
	Body       string
}

func probeHTTPBanner(ctx context.Context, ip string, port int) httpBanner {
	res, err := httpauth.Request(ctx, fmt.Sprintf("http://%s:%d/", ip, port), httpauth.RequestOptions{
		Method:           "GET",
		Timeout:          1200 * time.Millisecond,
		MaxResponseBytes: 16384,
	})
	if err != nil {
		return httpBanner{}
	}
	body := res.Body
	if len(body) > 2000 {
		body = body[:2000]
	}
	return httpBanner{
		Server:     res.Headers.Get("Server"),
		WWWAuth:    strings.Join(res.Headers.Values("WWW-Authenticate"), ", "),
		StatusCode: res.StatusCode,
		Body:       body,
	}
}

// EnrichCamera queries ONVIF metadata, capabilities, profiles, and tracking status.
func EnrichCamera(ctx context.Context, cam *model.Camera, auth *model.Auth) *model.Camera {
	httpPort := cam.HTTPPort
	if httpPort <= 0 {
		httpPort = cam.Port
	}
	if httpPort <= 0 {
		httpPort = 80
	}
	if cam.XAddr == "" {
		cam.XAddr = fmt.Sprintf("http://%s:%d/onvif/device_service", cam.IP, httpPort)
	}

	if info, err := protocol.GetDeviceInformation(ctx, cam.XAddr, auth); err == nil {
		if info.Manufacturer != "" {
			cam.Manufacturer = info.Manufacturer
		}
		if info.Model != "" {
			cam.Model = info.Model
		}
		if info.FirmwareVersion != "" {
			cam.FirmwareVersion = info.FirmwareVersion
		}
		if info.SerialNumber != "" {
			cam.SerialNumber = info.SerialNumber
		}
		cam.OnvifSupported = model.BoolPtr(true)
	}

	if netInfo, err := protocol.GetNetworkInterfaces(ctx, cam.XAddr, auth); err == nil {
		if netInfo.InterfaceToken != "" {
			cam.InterfaceToken = netInfo.InterfaceToken
		} else if cam.InterfaceToken == "" {
			cam.InterfaceToken = "eth0"
		}
		if cam.MAC == "" && netInfo.HwAddress != "" {
			cam.MAC = netInfo.HwAddress
		}
		if netInfo.PrefixLength > 0 {
			cam.PrefixLength = netInfo.PrefixLength
		} else if cam.PrefixLength <= 0 {
			cam.PrefixLength = 24
		}
		cam.DHCP = netInfo.DHCP
	}

	if caps, err := protocol.GetCapabilities(ctx, cam.XAddr, auth); err == nil {
		cam.PTZXAddr = caps.PTZXAddr
		cam.AnalyticsXAddr = caps.AnalyticsXAddr
		cam.MediaXAddr = caps.MediaXAddr
		cam.OnvifCapabilitiesKnown = true
	}

	if cam.MediaXAddr != "" && cam.PTZXAddr != "" && cam.ProfileToken == "" {
		if profiles, err := protocol.GetProfiles(ctx, cam.MediaXAddr, auth); err == nil && len(profiles) > 0 {
			cam.ProfileToken = profiles[0]
		}
	}

	if cam.Brand == "" {
		if cam.Manufacturer != "" {
			cam.Brand = cam.Manufacturer
		} else {
			cam.Brand = netutil.LookupOUIVendor(cam.MAC)
		}
	}
	cam.DetectedProtocol = protocol.DetectBrand(*cam)

	modelText := cam.Model + " " + cam.Name
	if cam.PTZXAddr != "" || ptzModelPattern.MatchString(modelText) {
		cam.CameraType = "ptz"
	} else if cam.OnvifCapabilitiesKnown {
		cam.CameraType = "fixed"
	} else if cam.CameraType == "" {
		cam.CameraType = "unknown"
	}

	trk := protocol.GetCameraTrackingStatus(ctx, *cam, auth)
	if trk.State != "" {
		cam.TrackingState = trk.State
	} else if trk.Supported {
		if trk.Enabled {
			cam.TrackingState = "enabled"
		} else {
			cam.TrackingState = "disabled"
		}
	} else {
		cam.TrackingState = "unknown"
	}
	if trk.Supported {
		cam.TrackingEnabled = model.BoolPtr(trk.Enabled)
		cam.TrackingReason = ""
	} else {
		cam.TrackingEnabled = nil
		if trk.Reason != "" {
			cam.TrackingReason = trk.Reason
		} else {
			cam.TrackingReason = "Không rõ"
		}
	}

	return cam
}

func findCameraByIP(m map[string]*model.Camera, ip string) *model.Camera {
	if c, ok := m[ip]; ok {
		return c
	}
	for _, c := range m {
		if c.IP == ip {
			return c
		}
	}
	return nil
}

func uniqueSortedInts(vals []int) []int {
	seen := make(map[int]struct{}, len(vals))
	out := make([]int, 0, len(vals))
	for _, v := range vals {
		if v <= 0 {
			continue
		}
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	sort.Ints(out)
	return out
}

// ScanLanCameras discovers cameras via ONVIF WS-Discovery, Hikvision SADP, TCP port scan, and ARP.
func ScanLanCameras(ctx context.Context, opts ScanOptions) []model.Camera {
	emit := func(p model.ScanProgress) {
		if opts.OnProgress != nil {
			opts.OnProgress(p)
		}
	}
	checkAborted := func() bool {
		if ctx.Err() != nil {
			emit(model.ScanProgress{Phase: "aborted", Percent: 0, Message: "Đã dừng quét theo yêu cầu."})
			return true
		}
		return false
	}

	if checkAborted() {
		return []model.Camera{}
	}

	prefixLen := opts.PrefixLength
	if prefixLen <= 0 || prefixLen > 32 {
		prefixLen = 24
	}
	ports := opts.Ports
	if len(ports) == 0 {
		ports = CommonCameraPorts
	}
	validHTTPOverride := 80
	if opts.HTTPPortOverride > 0 && opts.HTTPPortOverride <= 65535 {
		validHTTPOverride = opts.HTTPPortOverride
	}

	allIfaces := netutil.GetLanInterfaces()
	var ifaceIPs []string
	localIPSet := make(map[string]bool)
	if opts.LocalIP == "" || opts.LocalIP == "ALL" {
		for _, nic := range allIfaces {
			ifaceIPs = append(ifaceIPs, nic.Address)
			localIPSet[nic.Address] = true
		}
	} else {
		ifaceIPs = []string{opts.LocalIP}
		localIPSet[opts.LocalIP] = true
	}

	emit(model.ScanProgress{
		Phase:   "ws-discovery",
		Percent: 10,
		Message: "Đang phát gói tin ONVIF + Hikvision SADP trên mạng LAN...",
	})

	var wsResults []protocol.WSDiscoveryItem
	var sadpResults []model.Camera
	var discWG sync.WaitGroup
	discWG.Add(2)
	go func() {
		defer discWG.Done()
		wsResults = protocol.WSDiscovery(ctx, ifaceIPs, 2400*time.Millisecond)
	}()
	go func() {
		defer discWG.Done()
		sadpResults = protocol.SadpDiscovery(ctx, ifaceIPs, 2600*time.Millisecond)
	}()
	discWG.Wait()

	if checkAborted() {
		return []model.Camera{}
	}

	var mapMu sync.Mutex
	cameraMap := make(map[string]*model.Camera)

	for _, item := range sadpResults {
		c := item
		if existing, ok := cameraMap[c.IP]; ok && existing.MAC != "" && c.MAC != "" && existing.MAC != c.MAC {
			uniqueKey := c.IP + "#" + c.MAC
			c.ID = c.IP + "-" + c.MAC
			cameraMap[uniqueKey] = &c
		} else {
			cameraMap[c.IP] = &c
		}
	}

	for _, item := range wsResults {
		if existing := findCameraByIP(cameraMap, item.IP); existing != nil {
			existing.OnvifSupported = model.BoolPtr(true)
			if item.XAddr != "" {
				existing.XAddr = item.XAddr
			}
			if !strings.Contains(existing.DiscoverySource, "ONVIF") {
				existing.DiscoverySource += " + ONVIF"
			}
		} else {
			p := item.Port
			if p <= 0 {
				p = 80
			}
			name := item.Name
			if name == "" {
				name = "ONVIF Camera"
			}
			cameraMap[item.IP] = &model.Camera{
				ID:              item.IP,
				IP:              item.IP,
				Port:            p,
				HTTPPort:        p,
				XAddr:           item.XAddr,
				Name:            name,
				Model:           item.Model,
				MAC:             item.MAC,
				PrefixLength:    prefixLen,
				OpenPorts:       []int{p},
				OnvifSupported:  model.BoolPtr(true),
				DiscoverySource: "ONVIF WS-Discovery",
			}
		}
	}

	emit(model.ScanProgress{
		Phase:   "arp",
		Percent: 25,
		Message: fmt.Sprintf("Tìm thấy %d thiết bị qua SADP/ONVIF. Đang đọc bảng ARP...", len(cameraMap)),
	})

	arpMap := netutil.ParseArpTable(ctx)
	if checkAborted() {
		return []model.Camera{}
	}

	scanPorts := uniqueSortedInts(append(slices.Clone(ports), validHTTPOverride))
	effectiveHTTPPorts := uniqueSortedInts(append(slices.Clone(HTTPPorts), validHTTPOverride))

	targetBase := opts.SubnetIP
	if !netutil.IsValidIP(targetBase) {
		targetBase = opts.LocalIP
	}

	if opts.EnablePortScan && netutil.IsValidIP(targetBase) {
		hosts := netutil.ExpandSubnetHosts(targetBase, prefixLen, 512)
		minH := opts.StartHost
		if minH < 1 {
			minH = 1
		}
		if minH > 254 {
			minH = 254
		}
		maxH := opts.EndHost
		if maxH < minH || maxH > 254 {
			if maxH == 0 {
				maxH = 254
			} else if maxH < minH {
				maxH = minH
			} else if maxH > 254 {
				maxH = 254
			}
		}
		if prefixLen == 24 {
			parts := strings.Split(targetBase, ".")
			prefix3 := strings.Join(parts[:3], ".")
			hosts = make([]string, 0, maxH-minH+1)
			for h := minH; h <= maxH; h++ {
				hosts = append(hosts, fmt.Sprintf("%s.%d", prefix3, h))
			}
		}

		total := len(hosts)
		scannedHosts := make(map[string]bool, total)
		for _, h := range hosts {
			scannedHosts[h] = true
		}

		var scanned int64
		emit(model.ScanProgress{
			Phase:   "port-scan",
			Percent: 30,
			Scanned: model.IntPtr(0),
			Total:   model.IntPtr(total),
			Message: fmt.Sprintf("Đang quét %d địa chỉ IP trong dải mạng...", total),
		})

		RunWithConcurrency(ctx, hosts, 48, func(cctx context.Context, ip string, _ int) struct{} {
			if cctx.Err() != nil {
				return struct{}{}
			}
			if localIPSet[ip] {
				atomic.AddInt64(&scanned, 1)
				return struct{}{}
			}

			var pMu sync.Mutex
			var openPorts []int
			var pWG sync.WaitGroup
			for _, p := range scanPorts {
				pWG.Add(1)
				go func(port int) {
					defer pWG.Done()
					if cctx.Err() != nil {
						return
					}
					if CheckTCPPort(cctx, ip, port, 380*time.Millisecond) {
						pMu.Lock()
						openPorts = append(openPorts, port)
						pMu.Unlock()
					}
				}(p)
			}
			pWG.Wait()

			if cctx.Err() != nil {
				return struct{}{}
			}

			if len(openPorts) > 0 {
				sort.Ints(openPorts)
				arpEntry, hasArp := arpMap[ip]
				hasCameraPort := false
				hasHTTPPort := false
				for _, p := range openPorts {
					if slices.Contains(dedicatedCamPorts, p) {
						hasCameraPort = true
					}
					if slices.Contains(effectiveHTTPPorts, p) {
						hasHTTPPort = true
					}
				}
				hasCameraVendor := hasArp && arpEntry.Vendor != ""

				mapMu.Lock()
				existing := findCameraByIP(cameraMap, ip)
				if existing != nil {
					existing.OpenPorts = uniqueSortedInts(append(existing.OpenPorts, openPorts...))
					if existing.MAC == "" && hasArp {
						existing.MAC = arpEntry.MAC
					}
					if existing.Brand == "" && hasCameraVendor {
						existing.Brand = arpEntry.Vendor
					}
					mapMu.Unlock()
				} else {
					mapMu.Unlock()
					if hasCameraPort || hasCameraVendor || hasHTTPPort {
						httpPort := ResolveHTTPPort(openPorts, validHTTPOverride)
						var banner httpBanner
						if slices.Contains(openPorts, httpPort) {
							banner = probeHTTPBanner(cctx, ip, httpPort)
						}
						serverText := strings.ToLower(banner.Server + " " + banner.WWWAuth + " " + banner.Body)
						looksLikeCamera := hasCameraPort || hasCameraVendor || cameraBannerPattern.MatchString(serverText)
						if looksLikeCamera {
							name := "IP Camera"
							if hasCameraVendor {
								name = arpEntry.Vendor + " Camera"
							}
							mapMu.Lock()
							if findCameraByIP(cameraMap, ip) == nil {
								cameraMap[ip] = &model.Camera{
									ID:              ip,
									IP:              ip,
									Port:            httpPort,
									HTTPPort:        httpPort,
									XAddr:           fmt.Sprintf("http://%s:%d/onvif/device_service", ip, httpPort),
									Name:            name,
									Manufacturer:    arpEntry.Vendor,
									Brand:           arpEntry.Vendor,
									ServerHeader:    banner.Server,
									MAC:             arpEntry.MAC,
									PrefixLength:    prefixLen,
									OpenPorts:       openPorts,
									OnvifSupported:  model.BoolPtr(false),
									DiscoverySource: "LAN Port Scan",
								}
							}
							mapMu.Unlock()
						}
					}
				}
			}

			cur := int(atomic.AddInt64(&scanned, 1))
			if cur%25 == 0 || cur == total {
				pct := 30
				if total > 0 {
					pct = 30 + (cur*50)/total
				}
				mapMu.Lock()
				camCount := len(cameraMap)
				mapMu.Unlock()
				emit(model.ScanProgress{
					Phase:   "port-scan",
					Percent: pct,
					Scanned: model.IntPtr(cur),
					Total:   model.IntPtr(total),
					Message: fmt.Sprintf("Đã quét %d/%d IP (%d camera)...", cur, total, camCount),
				})
			}
			return struct{}{}
		})

		if checkAborted() {
			return []model.Camera{}
		}

		refreshedArp := netutil.ParseArpTable(ctx)
		for ip, entry := range refreshedArp {
			if scannedHosts[ip] {
				arpMap[ip] = entry
			}
		}

		for ip := range scannedHosts {
			if localIPSet[ip] {
				continue
			}
			arpEntry, ok := arpMap[ip]
			if !ok || !cameraVendorPattern.MatchString(arpEntry.Vendor) || findCameraByIP(cameraMap, ip) != nil {
				continue
			}
			cameraMap[ip] = &model.Camera{
				ID:              ip,
				IP:              ip,
				Port:            validHTTPOverride,
				HTTPPort:        validHTTPOverride,
				XAddr:           fmt.Sprintf("http://%s:%d/onvif/device_service", ip, validHTTPOverride),
				Name:            arpEntry.Vendor + " Camera",
				Manufacturer:    arpEntry.Vendor,
				Brand:           arpEntry.Vendor,
				MAC:             arpEntry.MAC,
				PrefixLength:    prefixLen,
				OpenPorts:       []int{},
				OnvifSupported:  model.BoolPtr(false),
				DiscoverySource: "LAN ARP · MAC " + arpEntry.Vendor,
			}
		}
	}

	if checkAborted() {
		return []model.Camera{}
	}

	camPtrs := make([]*model.Camera, 0, len(cameraMap))
	for _, c := range cameraMap {
		camPtrs = append(camPtrs, c)
	}

	emit(model.ScanProgress{
		Phase:   "enrich",
		Percent: 85,
		Message: fmt.Sprintf("Đang lấy thông tin chi tiết %d camera...", len(camPtrs)),
	})

	RunWithConcurrency(ctx, camPtrs, 10, func(cctx context.Context, cam *model.Camera, _ int) struct{} {
		if cctx.Err() != nil {
			return struct{}{}
		}
		if arpEntry, ok := arpMap[cam.IP]; ok {
			if cam.MAC == "" {
				cam.MAC = arpEntry.MAC
			}
			if cam.Brand == "" && arpEntry.Vendor != "" {
				cam.Brand = arpEntry.Vendor
			}
		}
		EnrichCamera(cctx, cam, opts.Auth)
		return struct{}{}
	})

	if checkAborted() {
		return []model.Camera{}
	}

	cameras := make([]model.Camera, 0, len(camPtrs))
	for _, c := range camPtrs {
		cameras = append(cameras, *c)
	}

	sort.Slice(cameras, func(i, j int) bool {
		a := netutil.IPToUint32(cameras[i].IP)
		b := netutil.IPToUint32(cameras[j].IP)
		if a != b {
			return a < b
		}
		return cameras[i].MAC < cameras[j].MAC
	})

	emit(model.ScanProgress{
		Phase:   "done",
		Percent: 100,
		Message: fmt.Sprintf("Hoàn tất! Tìm thấy %d camera IP.", len(cameras)),
	})

	return cameras
}
