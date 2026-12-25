package main

import (
	"errors"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"syscall"
	"time"

	"github.com/lxn/walk"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"

	"gecit/client/config"
	"gecit/client/status"
	"gecit/client/svcctl"
	"gecit/client/ui/icon"
)

const title = "Geçit VPN"

func init() { runtime.LockOSThread() } // pencere iletileri tek iş parçacığında

func main() {
	defer func() {
		if e := recover(); e != nil {
			walk.MsgBox(nil, title, fmt.Sprintf("Beklenmeyen hata: %v\n\n%s", e, debug.Stack()), walk.MsgBoxIconError)
			os.Exit(2)
		}
	}()
	name, _ := windows.UTF16PtrFromString(`Local\GecitVPN-UI`)
	if _, err := windows.CreateMutex(nil, false, name); errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		// Zaten açık: ikinci kopya yerine var olan pencereyi öne getir.
		if h := win.FindWindow(nil, syscall.StringToUTF16Ptr(title)); h != 0 {
			win.ShowWindow(h, win.SW_SHOW)
			win.ShowWindow(h, win.SW_RESTORE)
			win.SetForegroundWindow(h)
		}
		return
	}
	a := &app{path: svcctl.DefaultConfig()}
	if err := a.build(); err != nil {
		walk.MsgBox(nil, title, "Arayüz açılamadı: "+err.Error(), walk.MsgBoxIconError)
		os.Exit(1)
	}
	go a.watch()
	a.mw.Run()
	if a.tray != nil {
		a.tray.Dispose()
	}
}

// snapshot, arka planda toplanıp arayüz iş parçacığında uygulanan durumdur.
type snapshot struct {
	info    svcctl.Info
	infoErr error
	st      status.Status
	live    bool
	lastErr string
	lastLog string
	cfgTime time.Time
}

type app struct {
	path string
	mw   *walk.MainWindow
	tray *walk.NotifyIcon

	icons map[string]*walk.Icon
	image *walk.ImageView
	state *walk.Label
	line1 *walk.Label
	line2 *walk.TextLabel
	main  *walk.PushButton

	group               *walk.GroupBox
	full, split         *walk.RadioButton
	listLabel, hint     *walk.TextLabel
	list                *walk.ListBox
	input               *walk.LineEdit
	add, remove         *walk.PushButton
	kill, auto          *walk.CheckBox
	apply, revert       *walk.PushButton
	load, log, uninst   *walk.PushButton
	trayState, trayMain *walk.Action

	cfg      *config.Config // düzenlenen taslak; ayar yoksa nil
	cfgTime  time.Time
	dirty    bool
	busy     bool
	syncing  bool // programla yapılan değişiklikler olay üretmesin
	snap     snapshot
	toldTray bool
}

func (a *app) build() (err error) {
	// walk çağrılarının neredeyse hiçbiri normalde hata vermez; ilk hatayı sakla.
	ck := func(e error) {
		if err == nil {
			err = e
		}
	}
	if a.mw, err = walk.NewMainWindowWithName("GecitVPN"); err != nil {
		return err
	}
	font, e := walk.NewFont("Segoe UI", 9, 0)
	ck(e)
	big, e := walk.NewFont("Segoe UI Semibold", 15, 0)
	ck(e)
	a.mw.SetFont(font)
	ck(a.mw.SetTitle(title))
	if ic, e := walk.NewIconFromResourceId(7); e == nil {
		a.mw.SetIcon(ic)
	}
	a.icons = map[string]*walk.Icon{}
	for k, c := range map[string]color.NRGBA{"on": icon.Green, "wait": icon.Amber, "off": icon.Gray} {
		ic, e := walk.NewIconFromImageForDPI(icon.Draw(64, c), 96)
		ck(e)
		a.icons[k] = ic
	}
	if err != nil {
		return err
	}

	root := walk.NewVBoxLayout()
	ck(root.SetMargins(walk.Margins{HNear: 14, VNear: 14, HFar: 14, VFar: 12}))
	ck(root.SetSpacing(10))
	ck(a.mw.SetLayout(root))
	row := func(p walk.Container) *walk.Composite {
		c, e := walk.NewComposite(p)
		ck(e)
		l := walk.NewHBoxLayout()
		l.SetMargins(walk.Margins{})
		l.SetSpacing(6)
		ck(c.SetLayout(l))
		return c
	}
	button := func(p walk.Container, text string, f func()) *walk.PushButton {
		b, e := walk.NewPushButton(p)
		ck(e)
		ck(b.SetText(text))
		b.Clicked().Attach(f)
		return b
	}
	text := func(p walk.Container, s string) *walk.TextLabel {
		l, e := walk.NewTextLabel(p)
		ck(e)
		ck(l.SetText(s))
		return l
	}

	// ---- durum ----
	head := row(a.mw)
	head.Layout().SetSpacing(12)
	a.image, e = walk.NewImageView(head)
	ck(e)
	a.image.SetMode(walk.ImageViewModeZoom)
	ck(a.image.SetMinMaxSize(walk.Size{Width: 40, Height: 40}, walk.Size{Width: 40, Height: 40}))
	info, e := walk.NewComposite(head)
	ck(e)
	il := walk.NewVBoxLayout()
	il.SetMargins(walk.Margins{})
	il.SetSpacing(1)
	ck(info.SetLayout(il))
	a.state, e = walk.NewLabel(info)
	ck(e)
	a.state.SetFont(big)
	a.line1, e = walk.NewLabel(info)
	ck(e)
	_, e = walk.NewHSpacer(head)
	ck(e)
	a.main = button(head, "Bağlan", a.onMain)
	ck(a.main.SetMinMaxSize(walk.Size{Width: 120, Height: 34}, walk.Size{Width: 160, Height: 34}))
	a.line2 = text(a.mw, "")

	// ---- yönlendirme ----
	a.group, e = walk.NewGroupBox(a.mw)
	ck(e)
	ck(a.group.SetTitle("Yönlendirme"))
	gl := walk.NewVBoxLayout()
	gl.SetSpacing(7)
	ck(a.group.SetLayout(gl))
	a.full, e = walk.NewRadioButton(a.group)
	ck(e)
	ck(a.full.SetText("&Tüm trafik tünelden geçsin"))
	a.split, e = walk.NewRadioButton(a.group)
	ck(e)
	ck(a.split.SetText("&Yalnızca seçtiğim hedefler tünelden geçsin"))
	a.kill, e = walk.NewCheckBox(a.group)
	ck(e)
	ck(a.kill.SetText("Tünel koparsa &interneti kes (kill switch)"))
	a.listLabel = text(a.group, "")
	a.list, e = walk.NewListBox(a.group)
	ck(e)
	ck(a.list.SetMinMaxSize(walk.Size{Height: 110}, walk.Size{}))
	edit := row(a.group)
	a.input, e = walk.NewLineEdit(edit)
	ck(e)
	a.add = button(edit, "&Ekle", a.onAdd)
	a.remove = button(edit, "&Sil", a.onRemove)
	a.hint = text(a.group, "")
	act := row(a.group)
	_, e = walk.NewHSpacer(act)
	ck(e)
	a.revert = button(act, "&Vazgeç", func() { a.reload(); a.render() })
	a.apply = button(act, "&Uygula", a.onApply)

	a.full.Clicked().Attach(func() { a.setMode(config.Full) })
	a.split.Clicked().Attach(func() { a.setMode(config.Split) })
	a.kill.CheckedChanged().Attach(func() {
		if !a.syncing && a.cfg != nil {
			a.cfg.Routing.KillSwitch = a.kill.Checked()
			a.dirty = true
			a.render()
		}
	})
	a.input.KeyDown().Attach(func(k walk.Key) {
		if k == walk.KeyReturn {
			a.onAdd()
		}
	})
	a.input.TextChanged().Attach(a.buttons)
	a.list.CurrentIndexChanged().Attach(a.buttons)
	a.list.KeyDown().Attach(func(k walk.Key) {
		if k == walk.KeyDelete {
			a.onRemove()
		}
	})

	// ---- alt satır ----
	a.auto, e = walk.NewCheckBox(a.mw)
	ck(e)
	ck(a.auto.SetText("&Windows açılınca otomatik bağlan"))
	a.auto.CheckedChanged().Attach(func() {
		if on := a.auto.Checked(); !a.syncing {
			a.do("", func() error { return svcctl.SetAutoStart(on) })
		}
	})
	foot := row(a.mw)
	a.load = button(foot, "Ayar &dosyası yükle...", a.onLoad)
	a.log = button(foot, "&Günlüğü aç", a.onLog)
	_, e = walk.NewHSpacer(foot)
	ck(e)
	a.uninst = button(foot, "&Kaldır...", a.onUninstall)
	for _, w := range []walk.Widget{a.full, a.split, a.kill, a.auto} {
		ck(w.SetAlignment(walk.AlignHNearVCenter))
	}
	if err != nil {
		return err
	}

	a.mw.Closing().Attach(func(cancel *bool, _ walk.CloseReason) {
		if a.tray == nil {
			return
		}
		*cancel = true
		a.mw.Hide()
		if !a.toldTray {
			a.toldTray = true
			a.tray.ShowInfo(title, "Arayüz sistem tepsisinde çalışmaya devam ediyor.")
		}
	})
	a.buildTray()
	a.reload()
	a.snap = collect(a.path)
	a.render()
	ck(a.mw.SetMinMaxSize(walk.Size{Width: 460, Height: 560}, walk.Size{}))
	ck(a.mw.SetSize(walk.Size{Width: 500, Height: 600}))
	a.mw.Show()
	return err
}

func (a *app) buildTray() {
	t, err := walk.NewNotifyIcon(a.mw)
	if err != nil {
		return // tepsi yoksa pencere kapatılınca program kapanır
	}
	a.tray = t
	item := func(s string, f func()) *walk.Action {
		x := walk.NewAction()
		x.SetText(s)
		if f != nil {
			x.Triggered().Attach(f)
		}
		t.ContextMenu().Actions().Add(x)
		return x
	}
	a.trayState = item("", nil)
	a.trayState.SetEnabled(false)
	t.ContextMenu().Actions().Add(walk.NewSeparatorAction())
	a.trayMain = item("Bağlan", a.onMain)
	item("Pencereyi aç", a.show).SetDefault(true)
	t.ContextMenu().Actions().Add(walk.NewSeparatorAction())
	item("Arayüzden çık (VPN etkilenmez)", func() { walk.App().Exit(0) })
	t.MouseDown().Attach(func(_, _ int, b walk.MouseButton) {
		if b == walk.LeftButton {
			a.show()
		}
	})
	t.MessageClicked().Attach(a.show)
	t.SetIcon(a.icons["off"])
	t.SetVisible(true)
}

func (a *app) show() {
	a.mw.Show()
	win.ShowWindow(a.mw.Handle(), win.SW_RESTORE)
	win.SetForegroundWindow(a.mw.Handle())
}

// ---- durum izleme ----

func collect(path string) (s snapshot) {
	s.info, s.infoErr = svcctl.Query()
	s.st, s.live = status.Read(path)
	if fi, err := os.Stat(path); err == nil {
		s.cfgTime = fi.ModTime()
	}
	if !s.live {
		t := tail(svcctl.LogPath(path))
		s.lastErr, s.lastLog = lastError(t), lastLine(t)
	}
	return s
}

func tail(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const n = 4096
	if fi, err := f.Stat(); err == nil && fi.Size() > n {
		f.Seek(-n, 2)
	}
	b := make([]byte, n)
	k, _ := f.Read(b)
	return string(b[:k])
}

func (a *app) watch() {
	for range time.Tick(time.Second) {
		s := collect(a.path)
		a.mw.Synchronize(func() {
			a.snap = s
			// Ayar CLI'dan değiştiyse ve burada kaydedilmemiş değişiklik yoksa yenile.
			if !a.dirty && !a.busy && !s.cfgTime.Equal(a.cfgTime) {
				a.reload()
			}
			a.render()
		})
	}
}

func (a *app) reload() {
	a.dirty = false
	a.cfg, a.cfgTime = nil, time.Time{}
	if fi, err := os.Stat(a.path); err == nil {
		a.cfgTime = fi.ModTime()
		if c, err := config.Load(a.path); err == nil {
			a.cfg = c
		}
	}
	a.fillList()
}

// ---- çizim ----

func (a *app) targets() *[]string {
	if a.cfg.Routing.Mode == config.Full {
		return &a.cfg.Routing.Bypass
	}
	return &a.cfg.Routing.Include
}

func (a *app) fillList() {
	items := []string{}
	if a.cfg != nil {
		items = slices.Clone(*a.targets())
	}
	a.list.SetModel(items)
}

func (a *app) render() {
	a.syncing = true
	defer func() { a.syncing = false }()

	s := a.snap
	ic, state, l1, l2, btn := "off", "Bağlı değil", "", "", "Bağlan"
	if a.cfg != nil {
		l1 = shorten(a.cfg.Server.Endpoint, 44)
	}
	switch {
	case s.infoErr != nil:
		state, l2 = "Servise ulaşılamıyor", s.infoErr.Error()
	case s.info.State == svcctl.NotInstalled:
		state, btn = "Kurulu değil", "Kur ve bağlan"
		l2 = "Server'da add-client ile oluşturduğunuz .json dosyasını seçerek kurun."
		if a.cfg != nil {
			l2 = "Kayıtlı ayar bulundu. Kurmak için düğmeye basın."
		}
	case s.info.State == svcctl.Stopped:
		if l2 = "VPN kapalı; trafik normal bağlantınızdan geçiyor."; s.lastErr != "" {
			state, l2 = "Bağlanamadı", s.lastErr
		}
	case s.live && s.st.Connected():
		ic, state, btn = "on", "Bağlı", "Bağlantıyı kes"
		l1 += "  ·  " + s.st.Address
		l2 = fmt.Sprintf("Alınan %s  ·  Gönderilen %s  ·  Son el sıkışma %s",
			humanBytes(s.st.RX), humanBytes(s.st.TX), humanAgo(time.Since(s.st.LastHandshake)))
	default:
		ic, state, btn = "wait", "Bağlanıyor...", "Bağlantıyı kes"
		if l2 = "Server'dan yanıt bekleniyor."; s.lastErr != "" {
			l2 = s.lastErr
		} else if !s.live && s.lastLog != "" {
			l2 = s.lastLog // örn. server adı çözülemiyor
		} else if s.live && s.st.KillSwitch {
			l2 = "Server'dan yanıt bekleniyor. Kill switch açık olduğu için internet kesik."
		}
	}
	if a.busy {
		ic, state = "wait", "İşlem sürüyor..."
	}
	a.image.SetImage(a.icons[ic])
	setText(a.state, state)
	setText(a.line1, l1)
	if l2 = shorten(l2, 220); a.line2.Text() != l2 {
		a.line2.SetText(l2)
	}
	setButton(a.main, btn)
	if a.tray != nil {
		a.tray.SetIcon(a.icons[ic])
		a.tray.SetToolTip(title + ": " + state)
		a.trayState.SetText(state)
		a.trayMain.SetText(btn)
	}

	installed := s.info.State != svcctl.NotInstalled
	a.auto.SetChecked(s.info.AutoStart)
	a.auto.SetEnabled(installed && !a.busy)
	a.uninst.SetEnabled(installed && !a.busy)
	a.load.SetEnabled(!a.busy)
	a.main.SetEnabled(!a.busy && s.infoErr == nil)
	a.group.SetEnabled(a.cfg != nil && !a.busy)
	label, cue, hint := "Tünelden geçecek IP, ağ ve alan adları:", "örn. 10.0.0.0/8 ya da ornek.com", ""
	if a.cfg != nil {
		r := a.cfg.Routing
		full := r.Mode == config.Full
		a.full.SetChecked(full)
		a.split.SetChecked(!full)
		a.kill.SetChecked(full && r.KillSwitch)
		a.kill.SetEnabled(full && !a.busy)
		switch {
		case full:
			label, cue = "Tünel dışında kalacak IP ve ağlar (isteğe bağlı):", "örn. 192.168.0.0/16"
			if r.KillSwitch {
				hint = "Kill switch açıkken yerel ağdaki cihazlara da erişilemez."
			}
		case len(r.Include) == 0:
			hint = "Liste boş: hiçbir trafik tünele girmiyor."
		default:
			hint = "Alan adları alt alanlarını da kapsar. Tarayıcıda \"Güvenli DNS\" kapalı olmalı."
		}
	}
	if a.listLabel.Text() != label {
		a.listLabel.SetText(label)
		a.input.SetCueBanner(cue)
	}
	if a.hint.Text() != hint {
		a.hint.SetText(hint)
	}
	a.buttons()
}

func (a *app) buttons() {
	ok := a.cfg != nil && !a.busy
	a.add.SetEnabled(ok && a.input.Text() != "")
	a.remove.SetEnabled(ok && a.list.CurrentIndex() >= 0)
	a.apply.SetEnabled(ok && a.dirty)
	a.revert.SetEnabled(ok && a.dirty)
}

func setText(l *walk.Label, s string) {
	if l.Text() != s {
		l.SetText(s)
	}
}

func setButton(b *walk.PushButton, s string) {
	if b.Text() != s {
		b.SetText(s)
	}
}

// ---- eylemler ----

func (a *app) fail(err error) {
	a.show()
	walk.MsgBox(a.mw, title, err.Error(), walk.MsgBoxIconError)
}

// do, uzun sürebilen işi arka planda yapar; bu sırada denetimler kapalıdır.
func (a *app) do(done string, f func() error) {
	if a.busy {
		return
	}
	a.busy = true
	a.render()
	go func() {
		err := f()
		s := collect(a.path)
		a.mw.Synchronize(func() {
			a.busy, a.snap = false, s
			if !a.dirty {
				a.reload()
			}
			a.render()
			if err != nil {
				a.fail(err)
			} else if done != "" && a.tray != nil {
				a.tray.ShowInfo(title, done)
			}
		})
	}()
}

func (a *app) onMain() {
	switch {
	case a.snap.info.State == svcctl.NotInstalled && a.cfg == nil:
		a.show()
		a.onLoad()
	case a.snap.info.State == svcctl.NotInstalled:
		a.do("Kuruldu.", a.install)
	case a.snap.info.State == svcctl.Running:
		a.do("", svcctl.Stop)
	default:
		a.do("", svcctl.Start)
	}
}

func (a *app) install() error {
	return svcctl.Install(a.path, func(m string) {
		a.mw.Synchronize(func() { a.line2.SetText(m) })
	})
}

func (a *app) onLoad() {
	if a.busy {
		return
	}
	d := walk.FileDialog{Title: "Geçit ayar dosyasını seçin", Filter: "Geçit ayarı (*.json)|*.json|Tüm dosyalar|*.*"}
	if ok, err := d.ShowOpen(a.mw); err != nil {
		a.fail(err)
		return
	} else if !ok {
		return
	}
	c, err := config.Load(d.FilePath)
	if err != nil {
		a.fail(fmt.Errorf("Bu dosya geçerli bir Geçit ayarı değil (server'ın ürettiği .json dosyasını seçin): %w", err))
		return
	}
	if a.cfg != nil && walk.MsgBox(a.mw, title, "Mevcut ayar ve yönlendirme kuralları bu dosyadakilerle değiştirilecek. Devam edilsin mi?",
		walk.MsgBoxYesNo|walk.MsgBoxIconQuestion) != walk.DlgCmdYes {
		return
	}
	installed := a.snap.info.State != svcctl.NotInstalled
	a.dirty = false
	a.do("Ayar yüklendi. "+filepath.Base(d.FilePath)+" özel anahtar içerir; artık silebilirsiniz.", func() error {
		if err := c.Save(a.path); err != nil {
			return err
		}
		if !installed {
			return a.install()
		}
		_, err := svcctl.ApplyIfRunning()
		return err
	})
}

func (a *app) setMode(m string) {
	if a.syncing || a.cfg == nil || a.cfg.Routing.Mode == m {
		return
	}
	a.cfg.Routing.Mode = m
	a.dirty = true
	a.fillList()
	a.render()
}

func (a *app) onAdd() {
	t := a.input.Text()
	if a.cfg == nil || a.busy || t == "" {
		return
	}
	l := a.targets()
	n, err := config.Add(*l, t)
	if err == nil && a.cfg.Routing.Mode == config.Full {
		if _, d, _ := config.ParseTarget(t); d != "" {
			err = errors.New("Tünel dışı listesine yalnızca IP ya da ağ eklenebilir, alan adı eklenemez.")
		}
	}
	if err != nil {
		a.fail(err)
		return
	}
	if len(n) != len(*l) {
		*l, a.dirty = n, true
	}
	a.input.SetText("")
	a.fillList()
	a.render()
	a.input.SetFocus() // art arda ekleme yapılabilsin
}

func (a *app) onRemove() {
	i := a.list.CurrentIndex()
	if a.cfg == nil || a.busy || i < 0 {
		return
	}
	l := a.targets()
	*l = slices.Delete(slices.Clone(*l), i, i+1)
	a.dirty = true
	a.fillList()
	if n := len(*l); n > 0 {
		a.list.SetCurrentIndex(min(i, n-1))
	}
	a.render()
	a.list.SetFocus()
}

func (a *app) onApply() {
	if a.cfg == nil || a.busy {
		return
	}
	if err := a.cfg.Validate(); err != nil {
		a.fail(err)
		return
	}
	c := *a.cfg
	a.dirty = false
	a.do("", func() error {
		if err := c.Save(a.path); err != nil {
			return err
		}
		_, err := svcctl.ApplyIfRunning()
		return err
	})
}

func (a *app) onLog() {
	p := svcctl.LogPath(a.path)
	if _, err := os.Stat(p); err != nil {
		walk.MsgBox(a.mw, title, "Henüz günlük yok.", walk.MsgBoxIconInformation)
		return
	}
	dir, err := windows.GetWindowsDirectory()
	if err == nil {
		_, err = os.StartProcess(filepath.Join(dir, "notepad.exe"), []string{"notepad.exe", p}, &os.ProcAttr{})
	}
	if err != nil {
		a.fail(err)
	}
}

func (a *app) onUninstall() {
	if walk.MsgBox(a.mw, title, "VPN bağlantısı kesilecek ve servis kaldırılacak. Ayarlarınız kalır, yeniden kurabilirsiniz. Devam edilsin mi?",
		walk.MsgBoxYesNo|walk.MsgBoxIconWarning) == walk.DlgCmdYes {
		a.do("Servis kaldırıldı.", svcctl.Uninstall)
	}
}
