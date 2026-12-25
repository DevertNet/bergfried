// Bergfried: ⌘V (Ctrl+V outside macOS) pastes the clipboard of the computer you are sitting at into the
// sandbox's browser, without noVNC's clipboard panel. Only the paste you trigger reads the clipboard.
import UI from './app/ui.js';

const CONTROL = 0xffe3, V = 0x76;
// x11vnc drops clipboard text that arrives in the first seconds of the first connection after it started.
const SETTLE_MS = 12000;
// One line of plain ASCII (passwords, addresses, codes) is typed instead: it works at once, also in
// fields that refuse pasting, and stays out of the VM's clipboard. Other characters cannot be typed
// reliably: x11vnc can add only about twenty new ones to its keyboard.
const TYPEABLE = /^[\x20-\x7e]*$/;
const mac = /mac|iphone|ipad/i.test(navigator.platform);

let connectedAt = 0;
new MutationObserver(() => {
    const on = document.documentElement.classList.contains('noVNC_connected');
    connectedAt = on ? connectedAt || Date.now() : 0;
}).observe(document.documentElement, { attributes: true, attributeFilter: ['class'] });

const sink = document.createElement('textarea');
sink.setAttribute('aria-hidden', 'true');
sink.tabIndex = -1;
sink.style.cssText = 'position:fixed;left:-1000px;top:0;width:1px;height:1px;opacity:0';
document.body.appendChild(sink);

// The remote screen has the focus (not a field of noVNC's own panels).
const onScreen = (el) => el === sink || !!(el && el.closest && el.closest('#noVNC_container'));

window.addEventListener('keydown', (e) => {
    const mod = mac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey;
    if (!mod || e.altKey || e.key.toLowerCase() !== 'v' || !UI.rfb || !onScreen(e.target)) return;
    // Keep the key from noVNC, but not from the browser: its own paste event follows in the focused field.
    e.stopImmediatePropagation();
    sink.value = '';
    sink.focus({ preventScroll: true });
}, true);

window.addEventListener('paste', (e) => {
    if (!UI.rfb || !onScreen(e.target)) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    const text = (e.clipboardData.getData('text/plain') || '').replace(/\r\n?/g, '\n');
    UI.rfb.focus({ preventScroll: true });
    if (text) paste(UI.rfb, text);
}, true);

// The VNC clipboard of x11vnc is Latin-1 on the wire, but it hands the bytes on unchanged and the
// browser reads them as UTF-8. So every UTF-8 byte is sent as one Latin-1 character. (A server with the
// extended clipboard would do UTF-8 itself and gets the text as it is.)
function wire(rfb, text) {
    if (Object.keys(rfb._clipboardServerCapabilitiesFormats || {}).length) return text;
    return Array.from(new TextEncoder().encode(text), (b) => String.fromCharCode(b)).join('');
}

function paste(rfb, text) {
    // Command (Control) is still held on the remote side: noVNC releases what it sent itself. Control
    // is pressed around that, so the remote does not see a lone Alt tap (macOS Command arrives as Alt).
    rfb.sendKey(CONTROL, 'ControlLeft', true);
    rfb._keyboard._allKeysUp();
    rfb.sendKey(CONTROL, 'ControlLeft', false);

    if (TYPEABLE.test(text)) {
        for (const ch of text) rfb.sendKey(ch.charCodeAt(0), null);
        return;
    }
    setTimeout(() => {
        rfb.clipboardPasteFrom(wire(rfb, text));
        setTimeout(() => {
            rfb.sendKey(CONTROL, 'ControlLeft', true);
            rfb.sendKey(V, 'KeyV');
            rfb.sendKey(CONTROL, 'ControlLeft', false);
        }, 600); // the VM takes the clipboard over (browser_clipboard.sh) within 200 ms
    }, Math.max(0, connectedAt + SETTLE_MS - Date.now()));
}
