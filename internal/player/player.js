(function () {
  "use strict";

  var audio = new Audio();
  audio.preload = "metadata";
  var speeds = [1, 1.25, 1.5, 1.75, 2];
  var track = null, src = "", dlg = null, ui = {}, spans = [], now = -1;
  var follow = true, dragging = false, hover = -1, frame = 0, saved = 0;

  function clock(s) {
    if (!isFinite(s) || s < 0) return "0:00";
    s = Math.floor(s);
    var h = Math.floor(s / 3600), m = Math.floor(s / 60) % 60, sec = String(s % 60).padStart(2, "0");
    return h ? h + ":" + String(m).padStart(2, "0") + ":" + sec : m + ":" + sec;
  }

  function make(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  function button(cls, text, label) {
    var b = make("button", "player-btn " + cls, text);
    b.type = "button";
    if (label) { b.setAttribute("aria-label", label); b.title = label; }
    return b;
  }

  function labels(b) {
    return {
      close: b.dataset.close || "Close", follow: b.dataset.follow || "Back to the voice",
      back: b.dataset.back || "−15 s", forward: b.dataset.forward || "+15 s",
      play: b.dataset.playLabel || "Play", speed: b.dataset.speed || "Speed"
    };
  }

  function build(l) {
    dlg = make("dialog", "player");
    var head = make("header", "player-head");
    ui.title = make("div", "player-title");
    ui.close = button("player-close", "✕", l.close);
    head.append(ui.title, ui.close);
    ui.text = make("div", "player-text");
    ui.follow = button("player-follow", "↓ " + l.follow);
    ui.follow.hidden = true;
    var bar = make("footer", "player-bar");
    ui.wave = make("canvas", "player-wave");
    var row = make("div", "player-row");
    ui.time = make("span", "player-time", "0:00");
    var mid = make("div", "player-mid");
    ui.back = button("player-skip", "−15", l.back);
    ui.play = button("player-play", "▶", l.play);
    ui.fwd = button("player-skip", "+15", l.forward);
    mid.append(ui.back, ui.play, ui.fwd);
    var right = make("div", "player-right");
    ui.total = make("span", "player-time", "0:00");
    ui.speed = button("player-speed", "1×", l.speed);
    right.append(ui.total, ui.speed);
    row.append(ui.time, mid, right);
    bar.append(ui.wave, row);
    dlg.append(head, ui.text, ui.follow, bar);

    ui.close.addEventListener("click", function () { dlg.close(); });
    dlg.addEventListener("click", function (e) {
      if (e.target !== dlg) return;
      var r = dlg.getBoundingClientRect();
      if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) dlg.close();
    });
    dlg.addEventListener("close", function () { cancelAnimationFrame(frame); frame = 0; paintButtons(); });
    ui.play.addEventListener("click", toggle);
    ui.back.addEventListener("click", function () { seek(audio.currentTime - 15); });
    ui.fwd.addEventListener("click", function () { seek(audio.currentTime + 15); });
    ui.speed.addEventListener("click", function () {
      var i = (speeds.indexOf(audio.playbackRate) + 1) % speeds.length;
      audio.playbackRate = speeds[i];
      localStorage.setItem("player:speed", speeds[i]);
      ui.speed.textContent = String(speeds[i]).replace(".", ",") + "×";
    });
    ui.follow.addEventListener("click", function () { follow = true; ui.follow.hidden = true; scrollToNow(); });
    ["wheel", "touchmove"].forEach(function (ev) {
      ui.text.addEventListener(ev, function () { if (follow) { follow = false; ui.follow.hidden = now < 0; } }, {passive: true});
    });
    ui.text.addEventListener("click", function (e) {
      var s = e.target.closest(".player-cue");
      if (!s) return;
      seek(track.cues[+s.dataset.i].start);
      follow = true; ui.follow.hidden = true;
      if (audio.paused) audio.play();
    });
    ui.wave.addEventListener("pointerdown", function (e) {
      dragging = true; ui.wave.setPointerCapture(e.pointerId); seekAt(e);
    });
    ui.wave.addEventListener("pointermove", function (e) {
      hover = e.offsetX; if (dragging) seekAt(e); else draw();
    });
    ui.wave.addEventListener("pointerup", function () { dragging = false; });
    ui.wave.addEventListener("pointerleave", function () { hover = -1; draw(); });
    dlg.addEventListener("keydown", function (e) {
      if (e.target.closest("button") && (e.key === " " || e.key === "Enter")) return;
      if (e.key === " ") { e.preventDefault(); toggle(); }
      else if (e.key === "ArrowLeft") { e.preventDefault(); seek(audio.currentTime - 10); }
      else if (e.key === "ArrowRight") { e.preventDefault(); seek(audio.currentTime + 10); }
    });
    window.addEventListener("resize", function () { if (dlg.open) draw(); });
  }

  function render(title) {
    ui.title.textContent = title;
    ui.text.textContent = "";
    spans = [];
    var p = null, para = null;
    track.cues.forEach(function (c, i) {
      if (c.para !== para || !p) {
        p = make(c.head ? "h2" : "p", "player-para");
        ui.text.append(p);
        para = c.para;
      } else {
        p.append(" ");
      }
      var s = make("span", "player-cue", c.text);
      s.dataset.i = i;
      p.append(s);
      spans.push(s);
    });
    now = -1;
    ui.text.scrollTop = 0;
    ui.total.textContent = clock(track.duration);
  }

  function cueAt(t) {
    var lo = 0, hi = track.cues.length - 1, at = -1;
    while (lo <= hi) {
      var mid = (lo + hi) >> 1;
      if (track.cues[mid].start <= t) { at = mid; lo = mid + 1; } else hi = mid - 1;
    }
    return at;
  }

  function scrollToNow() {
    if (now >= 0) spans[now].scrollIntoView({block: "center", behavior: "smooth"});
  }

  function mark() {
    if (!track) return;
    var i = cueAt(audio.currentTime);
    if (i === now) return;
    if (now >= 0) spans[now].classList.remove("is-now");
    for (var k = Math.min(now, i) + 1; k <= Math.max(now, i); k++) {
      if (k >= 0 && spans[k]) spans[k].classList.toggle("is-past", k < i);
    }
    if (i < now) spans.slice(i + 1).forEach(function (s) { s.classList.remove("is-past"); });
    now = i;
    if (now >= 0) {
      spans[now].classList.add("is-now");
      if (follow && dlg.open) scrollToNow();
    }
  }

  function color(name, fallback) {
    return getComputedStyle(dlg).getPropertyValue(name).trim() || fallback;
  }

  function draw() {
    if (!dlg || !dlg.open || !track) return;
    var c = ui.wave, dpr = window.devicePixelRatio || 1;
    var w = c.clientWidth, h = c.clientHeight;
    if (c.width !== Math.round(w * dpr) || c.height !== Math.round(h * dpr)) {
      c.width = Math.round(w * dpr); c.height = Math.round(h * dpr);
    }
    var g = c.getContext("2d");
    g.setTransform(dpr, 0, 0, dpr, 0, 0);
    g.clearRect(0, 0, w, h);
    var peaks = track.peaks, step = 3, bars = Math.max(1, Math.floor(w / step));
    var dur = audio.duration || track.duration, played = dur ? audio.currentTime / dur * w : 0;
    var on = color("--accent", "#2e4b9b"), off = color("--line-strong", "#cdd0dc"), ahead = color("--ink-faint", "#8b90a2");
    for (var b = 0; b < bars; b++) {
      var from = Math.floor(b * peaks.length / bars), to = Math.max(from + 1, Math.floor((b + 1) * peaks.length / bars));
      var v = 0;
      for (var k = from; k < to && k < peaks.length; k++) v = Math.max(v, peaks[k]);
      var bh = Math.max(2, Math.pow(v, 0.8) * (h - 4)), x = b * step;
      g.fillStyle = x < played ? on : (hover >= 0 && x < hover ? ahead : off);
      g.fillRect(x, (h - bh) / 2, 2, bh);
    }
    g.fillStyle = on;
    g.fillRect(Math.min(played, w - 2), 0, 2, h);
  }

  function tick() {
    ui.time.textContent = clock(audio.currentTime);
    ui.total.textContent = clock(audio.duration || track.duration);
    ui.play.textContent = audio.paused ? "▶" : "❚❚";
    ui.play.classList.toggle("is-playing", !audio.paused);
    mark();
    draw();
    paintButtons();
    if (Math.abs(audio.currentTime - saved) > 5) save();
  }

  function loop() {
    tick();
    frame = !audio.paused && dlg.open ? requestAnimationFrame(loop) : 0;
  }

  function save() {
    saved = audio.currentTime;
    if (src) localStorage.setItem("player:" + src, String(Math.floor(saved)));
  }

  function seek(t) {
    var dur = audio.duration || (track && track.duration) || 0;
    audio.currentTime = Math.max(0, Math.min(t, dur - 0.1));
    tick();
  }

  function seekAt(e) {
    var r = ui.wave.getBoundingClientRect();
    seek((e.clientX - r.left) / r.width * (audio.duration || track.duration));
  }

  function toggle() {
    if (audio.paused) audio.play(); else audio.pause();
  }

  function buttons() {
    return Array.prototype.filter.call(document.querySelectorAll("[data-player-track]"), function (b) {
      return b.dataset.playerAudio === src;
    });
  }

  function paintButtons() {
    document.querySelectorAll("[data-player-track].is-on").forEach(function (b) {
      if (b.dataset.playerAudio !== src) {
        b.classList.remove("is-on");
        b.style.setProperty("--p", "0%");
        b.querySelector(".play-icon").textContent = "▶";
        b.querySelector(".play-time").textContent = b.dataset.label;
      }
    });
    buttons().forEach(function (b) {
      var dur = audio.duration || (track && track.duration) || 0;
      b.classList.add("is-on");
      b.style.setProperty("--p", dur ? (audio.currentTime / dur * 100) + "%" : "0%");
      b.querySelector(".play-icon").textContent = audio.paused ? "▶" : "❚❚";
      b.querySelector(".play-time").textContent = clock(audio.currentTime) + " / " + clock(dur);
    });
  }

  function show() {
    if (!document.body.contains(dlg)) document.body.append(dlg);
    if (!dlg.open) dlg.showModal();
    follow = true;
    ui.follow.hidden = true;
    tick();
    if (now >= 0) spans[now].scrollIntoView({block: "center"});
    if (!audio.paused && !frame) loop();
  }

  function open(b) {
    if (!dlg) build(labels(b));
    if (b.dataset.playerAudio === src && track) {
      show();
      if (audio.paused) audio.play();
      return;
    }
    b.classList.add("is-loading");
    fetch(b.dataset.playerTrack, {credentials: "same-origin"}).then(function (r) {
      if (!r.ok) throw new Error(r.status);
      return r.json();
    }).then(function (t) {
      save();
      track = t;
      src = b.dataset.playerAudio;
      render(b.dataset.title || "");
      audio.src = src;
      var speed = parseFloat(localStorage.getItem("player:speed")) || 1;
      audio.playbackRate = speed;
      ui.speed.textContent = String(speed).replace(".", ",") + "×";
      var at = parseFloat(localStorage.getItem("player:" + src)) || 0;
      saved = at;
      if (at > 5 && at < track.duration - 5) audio.currentTime = at;
      show();
      audio.play();
    }).catch(function () {
      b.classList.add("is-failed");
    }).finally(function () {
      b.classList.remove("is-loading");
    });
  }

  document.addEventListener("click", function (e) {
    var b = e.target.closest("[data-player-track]");
    if (!b) return;
    e.preventDefault();
    open(b);
  });
  document.addEventListener("player:stop", function () { audio.pause(); });
  audio.addEventListener("play", function () {
    document.dispatchEvent(new CustomEvent("player:play"));
    if (dlg && dlg.open && !frame) loop();
    tick();
  });
  ["pause", "timeupdate", "loadedmetadata", "ratechange", "seeked"].forEach(function (ev) {
    audio.addEventListener(ev, function () { if (track) tick(); });
  });
  audio.addEventListener("pause", save);
  audio.addEventListener("ended", function () {
    localStorage.removeItem("player:" + src);
    saved = 0;
  });
  document.addEventListener("htmx:afterSettle", paintButtons);
})();
