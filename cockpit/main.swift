import AppKit

let profile = FileManager.default.homeDirectoryForCurrentUser
    .appendingPathComponent("Library/Application Support/MemQL/Cockpit/Inference")
func statusText(_ raw: String, paused: Bool) -> String {
    if paused { return "Paused" }
    switch raw {
    case "waiting for work": return "Ready for requests"
    case "working": return "Generating a suggestion"
    case "Connecting": return "Connecting…"
    case "waiting for available memory": return "Waiting for memory"
    case "waiting for external power": return "Waiting for power"
    case "instance refused access (check pause, grants and revocation)": return "Access refused"
    default: return "Reconnecting…"
    }
}
final class CockpitApp: NSObject, NSApplicationDelegate, NSMenuDelegate {
    var item: NSStatusItem!
    let state = NSMenuItem()
    let toggle = NSMenuItem()
    var instance: URL?
    var running = false
    var paused: Bool { FileManager.default.fileExists(atPath: profile.appendingPathComponent("paused").path) }

    func configure(_ menu: NSMenu) {
        menu.autoenablesItems = false
        menu.delegate = self
        func title(_ text:String) {
            let row = menu.addItem(withTitle:text,action:nil,keyEquivalent:"")
            row.isEnabled = false
        }
        title("MemQL Cockpit")
        title(instance?.host ?? "No paired instance")
        menu.addItem(.separator())
        title("Qwen 3.5 4B · Local inference")
        state.isEnabled = false
        menu.addItem(state)
        toggle.action = #selector(change)
        toggle.target = self
        menu.addItem(toggle)
        menu.addItem(.separator())
        let open = menu.addItem(withTitle:"Open MemQL Interface",action:#selector(openInterface),keyEquivalent:"")
        open.target = self
        open.isEnabled = instance != nil
        let quit = menu.addItem(withTitle:"Quit Cockpit",action:#selector(finish),keyEquivalent:"q")
        quit.target = self
        refresh()
    }
    func refresh() {
        let raw = (try? String(contentsOf:profile.appendingPathComponent("state"),encoding:.utf8)) ?? "Connecting"
        state.title = running ? statusText(raw, paused:paused) : "Check pairing"
        toggle.title = paused ? "Resume inference" : "Pause inference"
        toggle.isEnabled = running
        item?.button?.toolTip = "MemQL Cockpit · " + state.title
    }
    func menuWillOpen(_ menu:NSMenu){ refresh() }
    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.setActivationPolicy(.accessory)
        item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        item.button?.image = MarkParser.image()
        if item.button?.image == nil { item.button?.title = "MemQL" }
        item.button?.setAccessibilityLabel("MemQL Cockpit")
        running = CockpitStart() == 0
        if running, let data = try? Data(contentsOf:profile.appendingPathComponent("settings.json")),
           let settings = try? JSONSerialization.jsonObject(with:data) as? [String:Any],
           let raw = settings["instance"] as? String, let url = URL(string:raw), url.scheme == "https" {
            instance = url
        }
        let menu = NSMenu()
        configure(menu)
        item.menu = menu
        Timer.scheduledTimer(withTimeInterval:3,repeats:true){[weak self] _ in self?.refresh()}
    }
    @objc func change() {
        if CockpitPause(paused ? 0 : 1) != 0 { NSSound.beep() }
        refresh()
    }
    @objc func openInterface(){ if let url = instance { NSWorkspace.shared.open(url) } }
    @objc func finish(){ NSApp.terminate(nil) }
    func applicationWillTerminate(_ notification: Notification){ CockpitStop() }
}
let args = Array(CommandLine.arguments.dropFirst())
if args == ["--check-model"] {exit(CockpitCheck())}
if args.count == 2 && args[0] == "--pair" {
    guard isatty(STDIN_FILENO) == 0 else {exit(2)}
    var bytes = args[1].utf8CString
    exit(bytes.withUnsafeMutableBufferPointer { CockpitPair($0.baseAddress) })
}
let app = NSApplication.shared
let cockpit = CockpitApp()
if args == ["--check-menu"] {
    let menu = NSMenu()
    cockpit.configure(menu)
    precondition(menu.items.count == 9 && !cockpit.toggle.isEnabled)
    precondition(statusText("working",paused:true)=="Paused")
    precondition(statusText("waiting for work",paused:false)=="Ready for requests")
    precondition(MarkParser.image() != nil)
    print("Cockpit menu, accessible controls and status checks passed")
    exit(0)
}
guard args.isEmpty else { exit(2) }
app.delegate = cockpit
app.run()
