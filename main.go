package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sptask/sptask_desktop_runner/internal/actions"
	"github.com/sptask/sptask_desktop_runner/internal/autostart"
	"github.com/sptask/sptask_desktop_runner/internal/notify"
	"github.com/sptask/sptask_desktop_runner/internal/protocol"
	"github.com/sptask/sptask_desktop_runner/internal/serveraddr"
	oscontext "github.com/sptask/sptask_desktop_runner/internal/context"
	"github.com/sptask/sptask_desktop_runner/internal/watcher"

	"github.com/gorilla/websocket"
)

var Version = "v1.0.0"

// DefaultServerURL is the SparTask address a release build offers on first start; the release
// workflow sets it with -ldflags "-X main.DefaultServerURL=...". A development build leaves it
// empty and asks for the address.
var DefaultServerURL string

// dialFailuresBeforeHint is how many failed connection attempts in a row pass before the saved
// address and the --reset hint are shown (attempts are 5 s apart).
const dialFailuresBeforeHint = 6

// maxPairAttempts bounds how often a typed address is asked again after pairing fails.
const maxPairAttempts = 5

type DeviceConfig struct {
	DeviceID    string `json:"device_id,omitempty"`
	DeviceName  string `json:"device_name"`
	DeviceToken string `json:"device_token"`
	ServerURL   string `json:"server_url"`
	WatchDir    string `json:"watch_dir,omitempty"`
}

type SafeWebSocket struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (s *SafeWebSocket) SetConn(c *websocket.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conn = c
}

func (s *SafeWebSocket) WriteJSON(v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil {
		return errors.New("bağlantı aktif değil")
	}
	return s.conn.WriteJSON(v)
}

func main() {
	serverFlag := flag.String("server", "", "SparTask adresi (ör. https://firma.spartask.ai); boşsa ilk eşleştirmede sorulur")
	frontendFlag := flag.String("frontend", "", "Geliştirme: ayrı çalışan web paneli adresi (ör. http://localhost:5173); boşsa sunucu adresi")
	watchDirFlag := flag.String("watch-dir", "", "İzlenecek yerel klasör yolu")
	autostartFlag := flag.String("autostart", "", "Otomatik başlatma ayarı: 'enable' veya 'disable'")
	resetFlag := flag.Bool("reset", false, "Kayıtlı cihaz bilgilerini sıfırla ve yeniden eşleştir")
	noBrowserFlag := flag.Bool("no-browser", false, "Tarayıcıyı otomatik açma, adresi konsola yaz")
	versionFlag := flag.Bool("version", false, "Versiyon bilgisini göster")
	flag.BoolVar(versionFlag, "v", false, "Versiyon bilgisini göster (kısa)")
	browserPathFlag := flag.String("browser-path", "", "Kayıt ve oynatma için Chrome/Edge yolu (boşsa otomatik bulunur)")
	recordFlag := flag.String("record", "", "Geliştirme: verilen adresten tarayıcı kaydı başlat (eşleştirme gerekmez)")
	replayFlag := flag.String("replay", "", "Geliştirme: verilen kayıt dosyasını oynat (eşleştirme gerekmez)")
	outFlag := flag.String("out", "recording.json", "Geliştirme: --record çıktısının yazılacağı dosya")
	headlessFlag := flag.Bool("headless", false, "Geliştirme: --replay sırasında tarayıcı penceresini gösterme")
	dataDirFlag := flag.String("data-dir", "", "Cihaz bilgisi, tarayıcı profili ve giden kutusu klasörü (boşsa kullanıcının Spartask klasörü)")
	browserDebugPortFlag := flag.Int("browser-debug-port", 0, "Geliştirme/test: runner tarayıcısını yalnızca 127.0.0.1 üzerinde bu hata ayıklama portuyla açar")
	approveAppFlag := flag.String("approve-app", "", "Masaüstü botunun çalışabileceği programı onayla (exe tam yolu); yalnızca bu bilgisayardan yapılır")
	revokeAppFlag := flag.String("revoke-app", "", "Bir programın masaüstü botu onayını kaldır (exe tam yolu)")
	listAppsFlag := flag.Bool("list-apps", false, "Masaüstü botu için onaylı programları listele")
	desktopReplayFlag := flag.String("desktop-replay", "", "Geliştirme: verilen masaüstü kayıt dosyasını oynat (eşleştirme gerekmez)")
	desktopRecordFlag := flag.String("desktop-record", "", "Geliştirme: virgülle ayrılmış programlarda (eczane.exe) masaüstü kaydı başlat; --out dosyasına yazar")
	flag.Parse()
	runnerOpts = runnerOptions{dataDir: *dataDirFlag, browserDebugPort: *browserDebugPortFlag}
	serverGiven := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "server" {
			serverGiven = true
		}
	})

	if *versionFlag {
		fmt.Printf("Spartask Desktop Runner %s (%s/%s)\n", Version, runtime.GOOS, runtime.GOARCH)
		return
	}

	if *approveAppFlag != "" || *revokeAppFlag != "" || *listAppsFlag {
		if err := runAppApprovals(*approveAppFlag, *revokeAppFlag, *listAppsFlag); err != nil {
			log.Fatalf("❌ %v", err)
		}
		return
	}

	if *desktopReplayFlag != "" || *desktopRecordFlag != "" {
		devCtx, stopDev := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		var devErr error
		if *desktopRecordFlag != "" {
			devErr = runDevDesktopRecord(devCtx, *desktopRecordFlag, *outFlag)
		} else {
			devErr = runDevDesktopReplay(devCtx, *desktopReplayFlag)
		}
		stopDev()
		if devErr != nil {
			log.Fatalf("❌ %v", devErr)
		}
		return
	}

	if *recordFlag != "" || *replayFlag != "" {
		devCtx, stopDev := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		var devErr error
		if *recordFlag != "" {
			devErr = runDevRecord(devCtx, *browserPathFlag, *recordFlag, *outFlag)
		} else {
			devErr = runDevReplay(devCtx, *browserPathFlag, *replayFlag, *headlessFlag)
		}
		stopDev()
		if devErr != nil {
			log.Fatalf("❌ %v", devErr)
		}
		return
	}

	// Autostart komut satırı yönetimi
	switch *autostartFlag {
	case "enable":
		if err := autostart.Enable(); err != nil {
			log.Fatalf("❌ Otomatik başlatma etkinleştirilemedi: %v", err)
		}
		log.Println("✅ Bilgisayar açılışında otomatik başlatma etkinleştirildi.")
		return
	case "disable":
		if err := autostart.Disable(); err != nil {
			log.Fatalf("❌ Otomatik başlatma kaldırılamadı: %v", err)
		}
		log.Println("✅ Bilgisayar açılışında otomatik başlatma devre dışı bırakıldı.")
		return
	}

	configPath := getConfigPath()

	if *resetFlag {
		_ = os.Remove(configPath)
		log.Println("🔄 Kayıtlı cihaz bilgileri sıfırlandı.")
	}

	config, err := loadConfig(configPath)
	previousWatchDir := ""
	if err == nil {
		previousWatchDir = config.WatchDir
	}
	isFirstPair := err != nil || config.DeviceToken == ""
	if !isFirstPair && serverGiven && !serveraddr.Same(*serverFlag, config.ServerURL) {
		log.Printf("🔄 Bu cihaz %s ile eşleşmiş; --server=%s verildi, yeni adresle yeniden eşleştiriliyor.", config.ServerURL, *serverFlag)
		isFirstPair = true
	}

	if isFirstPair {
		serverURL, token, err := pairDevice(serverGiven, *serverFlag, *frontendFlag, *noBrowserFlag)
		if err != nil {
			fatalf("❌ Eşleştirme başarısız: %v", err)
		}

		hostname, _ := os.Hostname()
		// A new pairing (first one, or another server) keeps the folder the person chose to watch.
		config = &DeviceConfig{
			DeviceName:  hostname,
			DeviceToken: token,
			ServerURL:   serverURL,
			WatchDir:    previousWatchDir,
		}

		// İlk eşleştirmede otomatik başlangıcı aç. Ayrı bir veri klasörüyle çalışan
		// runner (test ya da ikinci kopya) açılış kaydına dokunmaz: kayıt bu klasörü
		// bilmeden başlatır ve kullanıcının asıl runner'ının yerine geçerdi.
		switch {
		case runtime.GOOS != "windows":
		case runnerOpts.dataDir != "":
			log.Println("ℹ️ Ayrı veri klasörüyle çalışıyor; Windows açılış kaydı değiştirilmedi.")
		default:
			if autoErr := autostart.Enable(); autoErr != nil {
				log.Printf("⚠️ Windows başlangıcına kayıt yapılamadı: %v", autoErr)
			} else {
				log.Println("🚀 Windows başlangıcına otomatik kayıt yapıldı.")
			}
		}

		notify.ShowNotification("Spartask Asistanı", "Bilgisayarınız başarıyla bağlandı ve kullanıma hazır!")
	} else {
		log.Printf("✅ Kayıtlı cihaz bulundu: %s", config.DeviceName)
	}

	// İzlenecek klasörü belirle
	watchDir := *watchDirFlag
	if watchDir == "" && config.WatchDir != "" {
		watchDir = config.WatchDir
	}
	if watchDir == "" && runnerOpts.dataDir != "" {
		// A separate data folder keeps its inbox too, away from the user's Desktop.
		watchDir = filepath.Join(runnerOpts.dataDir, "inbox")
	}
	if watchDir == "" {
		watchDir = watcher.GetDefaultWatchDir()
	}

	config.WatchDir = watchDir
	_ = saveConfig(configPath, config)

	if isFirstPair {
		log.Printf("📁 İzleme klasörü oluşturuldu: %s", watchDir)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	safeWS := &SafeWebSocket{}
	app, err := newRunnerApp(ctx, safeWS, *browserPathFlag)
	if err != nil {
		fatalf("❌ Masaüstü asistanı hazırlanamadı: %v", err)
	}

	// 1. Folder Watcher Kurulumu
	folderWatcher, err := watcher.NewFolderWatcher(watchDir, func(filePath, fileName string, fileSize int64, ext string) {
		log.Printf("📄 Klasörde yeni dosya algılandı: %s (%d bytes)", fileName, fileSize)

		eventMsg := protocol.DesktopMessage{
			Type:      protocol.MsgTypeEvent,
			ID:        fmt.Sprintf("evt_%d", time.Now().UnixNano()),
			Timestamp: time.Now().Unix(),
			Payload: map[string]any{
				"event_name": "desktop.file_created",
				"data": map[string]any{
					"file_name":   fileName,
					"file_path":   filePath,
					"file_size":   fileSize,
					"extension":   ext,
					"device_name": config.DeviceName,
				},
			},
		}

		if err := safeWS.WriteJSON(eventMsg); err != nil {
			log.Printf("⚠️ Olay sunucuya iletilemedi (bağlantı çevrimdışı olabilir): %v", err)
		} else {
			log.Printf("📤 Olay sunucuya iletildi: %s -> desktop.file_created", fileName)
			notify.ShowNotification("Spartask Asistanı", fmt.Sprintf("📄 %s algılandı, bulut sürecine iletildi.", fileName))
		}
	})

	if err != nil {
		log.Printf("⚠️ Klasör izleyici başlatılamadı: %v", err)
	} else {
		_ = folderWatcher.Start(ctx)
		defer folderWatcher.Stop()
	}

	// 2. WebSocket bağlantısını başlat ve canlı tut
	runWebSocketClient(ctx, config, app, watchDir, pairingFrontend(*frontendFlag, config.ServerURL), *noBrowserFlag)

	// Tarayıcı işleri kapanmadan çıkılmaz; kalıcı profil ancak düzgün kapanışta yazılır.
	cancel()
	app.Wait()
}

// fatalf logs the error and exits. A double-clicked runner's window closes when it exits, so with a
// console the person presses Enter first and can read the message.
func fatalf(format string, args ...any) {
	log.Printf(format, args...)
	if serveraddr.StdinIsConsole() {
		fmt.Print("Kapatmak için Enter'a basın...")
		if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
			log.Printf("konsol okunamadı: %v", err)
		}
	}
	os.Exit(1)
}

// pairingServer is the server a new pairing goes to: --server when given, otherwise the address
// the person types on the console, with the release build's default offered.
func pairingServer(given bool, flagValue string) (string, error) {
	if given {
		return serveraddr.Normalize(flagValue)
	}
	return serveraddr.Ask(os.Stdin, os.Stdout, DefaultServerURL, serveraddr.StdinIsConsole())
}

// pairDevice pairs this computer and returns the server and the device token. When the address was
// typed on the console and pairing fails (a typo, an unreachable server, an expired approval), the
// person is asked again instead of the window closing.
func pairDevice(serverGiven bool, serverFlag, frontendFlag string, noBrowser bool) (string, string, error) {
	for attempt := 1; ; attempt++ {
		serverURL, err := pairingServer(serverGiven, serverFlag)
		if err != nil {
			return "", "", err
		}
		log.Printf("🔍 Cihaz eşleştirilmemiş. %s ile eşleştirme başlatılıyor...", serverURL)
		answered, token, err := startPairingFlow(serverURL, pairingFrontend(frontendFlag, serverURL), noBrowser)
		if err == nil {
			return answered, token, nil
		}
		if serverGiven || !serveraddr.StdinIsConsole() || attempt >= maxPairAttempts {
			return "", "", err
		}
		log.Printf("❌ Eşleştirme başarısız: %v", err)
		log.Println("↩️ Adresi kontrol edip yeniden girin.")
	}
}

// pairingFrontend is the web address sent with pair/init. The server builds the pairing link from
// the address the runner reached; older servers used this value instead, so it defaults to the
// server itself, where SaaS and on-prem serve the web app. --frontend is for a separate dev server.
func pairingFrontend(flagValue, serverURL string) string {
	if strings.TrimSpace(flagValue) != "" {
		return strings.TrimRight(strings.TrimSpace(flagValue), "/")
	}
	return serverURL
}

// 1. Eşleştirme Akışı (Browser-Based Single Click Pairing)
func startPairingFlow(serverURL, frontendURL string, noBrowser bool) (string, string, error) {
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "Ofis-Bilgisayari"
	}

	initURL := strings.TrimRight(serverURL, "/") + "/api/v1/desktop-runners/pair/init"
	reqBody, _ := json.Marshal(map[string]string{
		"device_name":       hostname,
		"platform":          runtime.GOOS,
		"frontend_base_url": frontendURL,
	})

	resp, err := http.Post(initURL, "application/json", bytes.NewBuffer(reqBody))
	if err != nil {
		return "", "", fmt.Errorf("sunucuya bağlanılamadı (%s): %w", initURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", "", fmt.Errorf("sunucu hata döndürdü (%d): %s", resp.StatusCode, string(body))
	}

	var initRes struct {
		SessionID string `json:"session_id"`
		PairURL   string `json:"pair_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&initRes); err != nil {
		return "", "", fmt.Errorf("eşleştirme yanıtı okunamadı (%s): %w", initURL, err)
	}
	// The server may redirect (http to https, an old address to a new one): the address that answered
	// is the one to poll, keep and connect to. The WebSocket dial does not follow redirects.
	if answered := resp.Request.URL; answered != nil && answered.Host != "" {
		serverURL = answered.Scheme + "://" + answered.Host
	}
	if initRes.SessionID == "" || initRes.PairURL == "" {
		return "", "", fmt.Errorf("sunucu eşleştirme bağlantısı döndürmedi (%s); adresin SparTask adresi olduğunu kontrol edin", initURL)
	}

	fmt.Println("\n==================================================================")
	fmt.Println("🤖 SPARTASK MASAÜSTÜ ASİSTANI (DESKTOP RUNNER)")
	fmt.Println("==================================================================")
	fmt.Println("Cihazınızı hesabınızla eşleştirmek için tarayıcınız açılıyor...")
	fmt.Println("Eğer açılmazsa aşağıdaki bağlantıyı tarayıcınızda açınız:")
	fmt.Println(initRes.PairURL)
	fmt.Println("==================================================================")

	if !noBrowser {
		openBrowser(initRes.PairURL)
	}

	// Onay durumunu yokla (Polling)
	statusURL := fmt.Sprintf("%s/api/v1/desktop-runners/pair/status?session_id=%s",
		strings.TrimRight(serverURL, "/"),
		initRes.SessionID,
	)

	fmt.Print("⏳ Web panelinden onay bekleniyor")
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	timeout := time.After(10 * time.Minute)

	for {
		select {
		case <-timeout:
			return "", "", fmt.Errorf("eşleştirme süresi doldu (10 dakika)")
		case <-ticker.C:
			fmt.Print(".")
			pollResp, err := http.Get(statusURL)
			if err != nil {
				continue
			}

			var statusRes struct {
				Status      string `json:"status"`
				DeviceToken string `json:"device_token"`
			}
			_ = json.NewDecoder(pollResp.Body).Decode(&statusRes)
			pollResp.Body.Close()

			if statusRes.Status == "APPROVED" && statusRes.DeviceToken != "" {
				fmt.Println("\n🎉 Cihaz web panelinden başarıyla onaylandı!")
				return serverURL, statusRes.DeviceToken, nil
			} else if statusRes.Status == "EXPIRED" || statusRes.Status == "REJECTED" {
				return "", "", fmt.Errorf("eşleştirme reddedildi veya süresi doldu")
			}
		}
	}
}

// 2. WebSocket Bağlantısı ve Mesaj Döngüsü
func runWebSocketClient(ctx context.Context, config *DeviceConfig, app *runnerApp, watchDir string, frontendURL string, noBrowser bool) {
	safeWS := app.ws
	wsURL := getWebSocketURL(config.ServerURL, config.DeviceToken)

	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt, syscall.SIGTERM)

	failedDials := 0
	for {
		log.Printf("🔌 Spartask Sunucusuna bağlanılıyor: %s", config.ServerURL)

		conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			if resp != nil && resp.StatusCode == http.StatusUnauthorized {
				log.Println("❌ Kayıtlı cihaz anahtarı sunucu tarafından reddedildi (cihaz veritabanında bulunamadı veya oturum geçersiz).")
				log.Println("🔄 Yeni cihaz eşleştirme süreci başlatılıyor...")
				answered, newToken, pairErr := startPairingFlow(config.ServerURL, frontendURL, noBrowser)
				if pairErr == nil && newToken != "" {
					config.ServerURL = answered
					config.DeviceToken = newToken
					_ = saveConfig(getConfigPath(), config)
					wsURL = getWebSocketURL(config.ServerURL, config.DeviceToken)
					log.Println("✅ Yeni cihaz başarıyla eşleştirildi. Bağlantı kuruluyor...")
					continue
				}
				log.Printf("⚠️ Yeniden eşleştirme başarısız: %v. Lütfen --reset parametresi ile yeniden deneyin.", pairErr)
			}

			failedDials++
			log.Printf("⚠️ Bağlantı kurulamadı: %v. 5 saniye sonra tekrar denenecek...", err)
			if failedDials%dialFailuresBeforeHint == 0 {
				log.Printf("ℹ️ Kayıtlı SparTask adresi: %s. Adres yanlışsa runner'ı --reset ile başlatıp doğru adresi girin.", config.ServerURL)
			}
			time.Sleep(5 * time.Second)
			continue
		}

		failedDials = 0
		safeWS.SetConn(conn)
		app.flushOutbox()

		log.Println("🟢 BAĞLANTI BAŞARILI: Spartask Asistanı arka planda aktif ve hazır!")
		printBanner(config.DeviceName, watchDir)

		done := make(chan struct{})

		// Okuma Döngüsü
		go func() {
			defer close(done)
			for {
				var msg protocol.DesktopMessage
				err := conn.ReadJSON(&msg)
				if err != nil {
					log.Printf("⚠️ Bağlantı kesildi: %v", err)
					safeWS.SetConn(nil)
					return
				}

				handleIncomingCommand(app, msg)
			}
		}()

		// Heartbeat Ping Döngüsü (15 saniyede bir)
		ticker := time.NewTicker(15 * time.Second)
		var exitLoop bool

		for !exitLoop {
			select {
			case <-done:
				ticker.Stop()
				exitLoop = true
			case <-ticker.C:
				pingMsg := protocol.DesktopMessage{
					Type:      protocol.MsgTypePing,
					ID:        fmt.Sprintf("ping_%d", time.Now().Unix()),
					Timestamp: time.Now().Unix(),
				}
				if err := safeWS.WriteJSON(pingMsg); err != nil {
					log.Printf("⚠️ Ping gönderilemedi: %v", err)
					safeWS.SetConn(nil)
					_ = conn.Close()
					exitLoop = true
				}
			case <-interrupt:
				log.Println("🛑 Kapatma sinyali alındı, bağlantı sonlandırılıyor...")
				_ = safeWS.WriteJSON(protocol.DesktopMessage{
					Type:      protocol.MsgTypeRegistered,
					ID:        "close",
					Timestamp: time.Now().Unix(),
				})
				safeWS.SetConn(nil)
				_ = conn.Close()
				return
			case <-ctx.Done():
				return
			}
		}

		time.Sleep(3 * time.Second)
	}
}

func handleIncomingCommand(app *runnerApp, msg protocol.DesktopMessage) {
	safeWS := app.ws
	switch msg.Type {
	case protocol.MsgTypeRegistered:
		log.Println("🎉 Sunucu kaydı doğrulandı. Asistan görevleri dinliyor.")

	case protocol.MsgTypePong:
		// Heartbeat başarılı

	case protocol.MsgTypeAgentResult:
		summary, _ := msg.Payload["summary"].(string)
		status, _ := msg.Payload["status"].(string)
		log.Printf("🤖 Ajan Görev Sonucu [%s]: %s", status, summary)
		notify.ShowNotification("Spartask Otonom Ajan", summary)

	case protocol.MsgTypeCommand:
		action, _ := msg.Payload["action"].(string)
		params, _ := msg.Payload["parameters"].(map[string]any)

		log.Printf("⚡ Görev Alındı: %s", action)
		if strings.HasPrefix(action, "browser.") {
			app.handleBrowserCommand(msg.ID, action, params)
			return
		}
		if strings.HasPrefix(action, "desktop.") {
			app.handleDesktopCommand(msg.ID, action, params)
			return
		}

		var res protocol.DesktopMessage
		res.Type = protocol.MsgTypeCommandResult
		res.ID = msg.ID
		res.Timestamp = time.Now().Unix()

		switch action {
		case "notify":
			title, _ := params["title"].(string)
			message, _ := params["message"].(string)
			if title == "" {
				title = "Spartask Asistanı"
			}
			notify.ShowNotification(title, message)
			res.Payload = map[string]any{"success": true}

		case "file.move":
			sourcePath, _ := params["source_path"].(string)
			destPath, _ := params["destination_path"].(string)
			createDirs := true
			if cd, ok := params["create_dirs"].(bool); ok {
				createDirs = cd
			}

			err := actions.MoveFile(sourcePath, destPath, createDirs)
			if err != nil {
				res.Payload = map[string]any{"success": false, "error": err.Error()}
			} else {
				log.Printf("📦 Dosya Taşındı: %s -> %s", sourcePath, destPath)
				res.Payload = map[string]any{
					"success":          true,
					"source_path":      sourcePath,
					"destination_path": destPath,
				}
			}

		case "file.read":
			filePath, _ := params["file_path"].(string)
			encoding, _ := params["encoding"].(string)

			content, size, err := actions.ReadFile(filePath, encoding)
			if err != nil {
				res.Payload = map[string]any{"success": false, "error": err.Error()}
			} else {
				res.Payload = map[string]any{
					"success":   true,
					"content":   content,
					"file_size": size,
					"file_path": filePath,
				}
			}

		case "file.write":
			filePath, _ := params["file_path"].(string)
			content, _ := params["content"].(string)
			mode, _ := params["mode"].(string)

			err := actions.WriteFile(filePath, content, mode)
			if err != nil {
				res.Payload = map[string]any{"success": false, "error": err.Error()}
			} else {
				log.Printf("✍️ Dosya Yazıldı: %s", filePath)
				res.Payload = map[string]any{
					"success":   true,
					"file_path": filePath,
				}
			}

		case "file.list":
			dirPath, _ := params["dir_path"].(string)
			extension, _ := params["extension"].(string)
			files, err := actions.ListFiles(dirPath, extension)
			if err != nil {
				res.Payload = map[string]any{"success": false, "error": err.Error()}
			} else {
				res.Payload = map[string]any{
					"success": true,
					"files":   files,
					"count":   len(files),
				}
			}

		case "excel.read":
			filePath, _ := params["file_path"].(string)
			sheetName, _ := params["sheet_name"].(string)
			maxRows := 0
			if mr, ok := params["max_rows"].(float64); ok {
				maxRows = int(mr)
			}
			rows, headers, err := actions.ReadExcelRows(filePath, sheetName, maxRows)
			if err != nil {
				res.Payload = map[string]any{"success": false, "error": err.Error()}
			} else {
				res.Payload = map[string]any{
					"success":   true,
					"headers":   headers,
					"rows":      rows,
					"row_count": len(rows),
				}
			}

		case "context.detect":
			fallbackFolder, _ := params["fallback_folder"].(string)
			osCtx, err := oscontext.DetectOSContext(context.Background(), fallbackFolder)
			if err != nil {
				res.Payload = map[string]any{"success": false, "error": err.Error()}
			} else {
				res.Payload = map[string]any{
					"success":    true,
					"os_context": osCtx,
				}
			}

		default:
			res.Payload = map[string]any{
				"success": false,
				"error":   fmt.Sprintf("Bilinmeyen veya henüz desteklenmeyen eylem: %s", action),
			}
		}

		_ = safeWS.WriteJSON(res)
	}
}

// 3. Yardımcı Fonksiyonlar
func getWebSocketURL(serverURL, token string) string {
	u, err := url.Parse(serverURL)
	if err != nil {
		u, _ = url.Parse("http://localhost:8080")
	}

	wsScheme := "ws"
	if u.Scheme == "https" {
		wsScheme = "wss"
	}

	return fmt.Sprintf("%s://%s/api/v1/desktop-runners/ws?token=%s", wsScheme, u.Host, token)
}

func getConfigPath() string {
	var dir string
	if runnerOpts.dataDir != "" {
		dir = runnerOpts.dataDir
	} else if runtime.GOOS == "windows" {
		dir = os.Getenv("APPDATA")
		if dir == "" {
			dir = os.Getenv("USERPROFILE")
		}
		dir = filepath.Join(dir, "Spartask")
	} else {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".spartask")
	}

	_ = os.MkdirAll(dir, 0755)
	return filepath.Join(dir, "device.json")
}

func loadConfig(path string) (*DeviceConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var config DeviceConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, err
	}
	return &config, nil
}

func saveConfig(path string, config *DeviceConfig) error {
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

func openBrowser(url string) {
	var err error
	switch runtime.GOOS {
	case "windows":
		err = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		err = exec.Command("open", url).Start()
	case "linux":
		err = exec.Command("xdg-open", url).Start()
	default:
		err = fmt.Errorf("desteklenmeyen platform")
	}
	if err != nil {
		log.Printf("⚠️ Tarayıcı otomatik açılamadı: %v", err)
	}
}

func printBanner(deviceName, watchDir string) {
	fmt.Println("==================================================================")
	fmt.Printf("🖥️  SPARTASK ASİSTANI AKTİF | Cihaz: %s\n", deviceName)
	fmt.Printf("📁  İzlenen Klasör: %s\n", watchDir)
	fmt.Printf("🚀  Açılışta Başlatma: %v\n", autostart.IsEnabled())
	fmt.Println("Arka planda iş akışları ve ofis görevleri bekleniyor...")
	fmt.Println("Durdurmak için Ctrl+C tuşlarına basabilirsiniz.")
	fmt.Println("==================================================================")
}
