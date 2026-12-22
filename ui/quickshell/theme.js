.pragma library

// Catppuccin Mocha palette matching the finalized hyprflow Option B prototype
var crust    = "#11111b";
var mantle   = "#181825";
var base     = "#1e1e2e";
var surface0 = "#313244";
var surface1 = "#45475a";
var surface2 = "#585b70";
var overlay0 = "#6c7086";
var overlay1 = "#7f849c";
var subtext0 = "#a6adc8";
var subtext1 = "#bac2de";
var text     = "#cdd6f4";

var lavender = "#b4befe";
var gold     = "#f9e2af";
var cyan     = "#89dceb";
var violet   = "#cba6f7";
var green    = "#a6e3a1";
var amber    = "#fab387";
var red      = "#f38ba8";

var monoFont = "JetBrainsMono Nerd Font, JetBrains Mono, monospace";

function statusColor(kind, host, status) {
    if (kind === "master") {
        return status === "failed" ? red : gold;
    }
    switch (status) {
    case "running":
        return (host && host.indexOf("ssh://") === 0) ? violet : cyan;
    case "done":
        return green;
    case "gate_pending":
    case "waiting_input":
    case "need_human":
        return amber;
    case "failed":
    case "blocked":
        return red;
    case "queued_lock":
        return gold;
    default:
        return overlay0;
    }
}

function statusBadgeText(status) {
    switch (status) {
    case "running":       return "RUNNING";
    case "done":          return "DONE";
    case "gate_pending":  return "GATE";
    case "waiting_input": return "INPUT";
    case "queued_lock":   return "LOCK WAIT";
    case "failed":        return "FAILED";
    case "blocked":       return "BLOCKED";
    case "paused":        return "PAUSED";
    default:              return "PENDING";
    }
}

function hostBadgeText(host) {
    if (!host || host === "local") {
        return "[LOCAL]";
    }
    if (host.indexOf("ssh://") === 0) {
        return "[SSH: " + host.slice(6) + "]";
    }
    return "[" + host + "]";
}

function formatTime(unixSec) {
    if (!unixSec) return "--:--:--";
    var d = new Date(unixSec * 1000);
    function pad(n) { return n < 10 ? "0" + n : "" + n; }
    return pad(d.getHours()) + ":" + pad(d.getMinutes()) + ":" + pad(d.getSeconds());
}
