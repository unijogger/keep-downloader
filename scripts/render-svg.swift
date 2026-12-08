// render-svg <in.svg> <out.png> <size>: 用系统的 WebKit 把 SVG 渲染成透明背景的方形 PNG。
// scripts/make-icons.sh 用它生成应用图标, 只能在 macOS 上运行。
import Cocoa
import WebKit

let args = CommandLine.arguments
let input = URL(fileURLWithPath: args[1]), output = URL(fileURLWithPath: args[2])
let size = Double(args[3])!

final class Renderer: NSObject, WKNavigationDelegate {
    func webView(_ web: WKWebView, didFinish navigation: WKNavigation!) {
        let config = WKSnapshotConfiguration()
        config.snapshotWidth = NSNumber(value: size / Double(web.window?.backingScaleFactor ?? 1))
        web.takeSnapshot(with: config) { image, error in
            guard let image = image, let cg = image.cgImage(forProposedRect: nil, context: nil, hints: nil) else {
                FileHandle.standardError.write("render failed: \(String(describing: error))\n".data(using: .utf8)!)
                exit(1)
            }
            let rep = NSBitmapImageRep(cgImage: cg)
            rep.size = NSSize(width: size, height: size)
            try! rep.representation(using: .png, properties: [:])!.write(to: output)
            exit(0)
        }
    }
}

let app = NSApplication.shared
app.setActivationPolicy(.prohibited)
let window = NSWindow(contentRect: NSRect(x: -20000, y: -20000, width: size, height: size), styleMask: [.borderless], backing: .buffered, defer: false)
let web = WKWebView(frame: NSRect(x: 0, y: 0, width: size, height: size))
web.setValue(false, forKey: "drawsBackground")
window.contentView = web
let renderer = Renderer()
web.navigationDelegate = renderer
let svg = try! String(contentsOf: input)
web.loadHTMLString("<html><body style='margin:0;background:transparent'><img src='data:image/svg+xml;base64,\(Data(svg.utf8).base64EncodedString())' style='display:block;width:\(Int(size))px;height:\(Int(size))px'></body></html>", baseURL: nil)
window.orderFrontRegardless()
DispatchQueue.main.asyncAfter(deadline: .now() + 20) { exit(2) }
app.run()
