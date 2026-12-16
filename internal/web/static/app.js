"use strict";

(function () {
  var flashParams = ["ok", "err"];

  function dropFlashFromURL() {
    var u = new URL(location.href);
    var had = flashParams.some(function (p) { return u.searchParams.has(p); });
    if (!had) return;
    flashParams.forEach(function (p) { u.searchParams.delete(p); });
    history.replaceState(history.state, "", u.pathname + (u.search === "?" ? "" : u.search) + u.hash);
  }

  function isPageSwap(evt) {
    var ctx = evt.detail && evt.detail.ctx;
    return !!ctx && ctx.target === document.body;
  }

  document.addEventListener("htmx:before:request", function (evt) {
    if (isPageSwap(evt)) document.documentElement.classList.add("is-loading");
  });
  document.addEventListener("htmx:finally:request", function (evt) {
    if (isPageSwap(evt)) document.documentElement.classList.remove("is-loading");
  });

  var keptScroll = null;
  document.addEventListener("htmx:before:swap", function (evt) {
    if (!isPageSwap(evt)) return;
    var ctx = evt.detail.ctx;
    var raw = ctx.response && ctx.response.raw;
    var to = new URL((raw && raw.url) || ctx.request.action, location.href);
    var samePage = to.pathname === location.pathname;
    keptScroll = ctx.sourceElement.tagName === "FORM" && samePage ? window.scrollY : 0;
  });
  document.addEventListener("htmx:after:swap", function (evt) {
    if (!isPageSwap(evt) || keptScroll === null) return;
    if (!evt.detail.ctx.request.anchor) window.scrollTo(0, keptScroll);
    keptScroll = null;
    var target = document.querySelector("[autofocus]") || document.querySelector(".note[role=alert]");
    if (target && target.focus) target.focus({ preventScroll: true });
  });
  document.addEventListener("htmx:after:history:push", dropFlashFromURL);
  document.addEventListener("htmx:after:history:replace", dropFlashFromURL);
  document.addEventListener("htmx:error", function (evt) {
    var ctx = evt.detail && evt.detail.ctx;
    if (ctx && ctx.target === document.body && ctx.request.method === "GET") location.assign(ctx.request.action);
  });

  var busyNotes = new WeakMap();
  document.addEventListener("htmx:before:request", function (evt) {
    var form = evt.target;
    if (!(form instanceof HTMLFormElement) || !form.dataset.busyNote) return;
    var note = document.createElement("p");
    note.className = "busy-note";
    note.setAttribute("role", "status");
    var started = Date.now();
    var tick = function () {
      note.textContent = form.dataset.busyNote + " " + Math.round((Date.now() - started) / 1000) + " s";
    };
    tick();
    var row = form.querySelector(".form-row");
    (row || form).insertAdjacentElement(row ? "afterend" : "beforeend", note);
    busyNotes.set(form, { note: note, timer: setInterval(tick, 1000) });
  });
  document.addEventListener("htmx:finally:request", function (evt) {
    var busy = busyNotes.get(evt.target);
    if (!busy) return;
    clearInterval(busy.timer);
    busy.note.remove();
    busyNotes.delete(evt.target);
  });

  document.addEventListener("change", function (e) {
    var el = e.target;
    if (el.matches && el.matches("[data-autosubmit]") && el.form) el.form.requestSubmit();
  });

  document.addEventListener("click", function (e) {
    var btn = e.target.closest("[data-copy]");
    if (!btn) return;
    var el = document.getElementById(btn.dataset.copy);
    if (!el || !navigator.clipboard) return;
    navigator.clipboard.writeText(el.textContent.trim()).then(function () {
      var was = btn.textContent;
      btn.textContent = btn.dataset.copied || "Copied";
      setTimeout(function () { btn.textContent = was; }, 1600);
    });
  });

  function timePhrases() {
    var meta = document.querySelector('meta[name="kobibri-time"]');
    try { return meta ? JSON.parse(meta.content) : null; } catch (_) { return null; }
  }

  function say(phrase, n) { return phrase.replace("{n}", String(n)); }

  function agoText(p, s) {
    if (s < 60) return p.justNow;
    if (s < 3600) return say(p.minAgo, Math.floor(s / 60));
    if (s < 86400) return say(p.hAgo, Math.floor(s / 3600));
    if (s < 30 * 86400) return say(p.dAgo, Math.floor(s / 86400));
    return null;
  }

  function durationText(p, s) {
    if (s < 60) return say(p.sec, Math.floor(s));
    if (s < 3600) return say(p.min, Math.round(s / 60));
    var h = Math.floor(s / 3600);
    return say(p.h, h) + " " + say(p.min, Math.floor(s / 60) - h * 60);
  }

  function tickClocks() {
    var p = timePhrases();
    if (!p) return;
    var now = Date.now();
    document.querySelectorAll("time[data-ago], time[data-since]").forEach(function (el) {
      var at = Date.parse(el.dateTime);
      if (isNaN(at)) return;
      var s = Math.max(0, (now - at) / 1000);
      var text = el.hasAttribute("data-ago") ? agoText(p, s) : durationText(p, s);
      if (text && el.textContent !== text) el.textContent = text;
    });
  }

  setInterval(tickClocks, 1000);
  dropFlashFromURL();
})();

(function () {
  var audio = new Audio();
  audio.preload = "none";

  function clock(s) {
    if (!isFinite(s)) return "";
    s = Math.floor(s);
    return Math.floor(s / 60) + ":" + String(s % 60).padStart(2, "0");
  }

  function current() {
    if (!audio.src) return null;
    return Array.prototype.find.call(document.querySelectorAll(".play[data-src]"), function (b) {
      return new URL(b.dataset.src, location.href).href === audio.src;
    }) || null;
  }

  function paint() {
    document.querySelectorAll(".play.is-on").forEach(function (b) { b.classList.remove("is-on"); });
    var b = current();
    if (!b) return;
    var playing = !audio.paused;
    b.classList.toggle("is-on", playing || audio.currentTime > 0);
    b.setAttribute("aria-pressed", playing ? "true" : "false");
    b.querySelector(".play-icon").textContent = playing ? "❚❚" : "▶";
    var left = audio.duration - audio.currentTime;
    b.querySelector(".play-time").textContent = audio.currentTime > 0 && isFinite(left) ? clock(audio.currentTime) + " / " + clock(audio.duration) : b.dataset.label;
    b.style.setProperty("--p", audio.duration ? (audio.currentTime / audio.duration * 100) + "%" : "0%");
  }

  function reset(b) {
    if (!b) return;
    b.querySelector(".play-icon").textContent = "▶";
    b.querySelector(".play-time").textContent = b.dataset.label;
    b.setAttribute("aria-pressed", "false");
    b.style.setProperty("--p", "0%");
  }

  document.addEventListener("click", function (e) {
    var b = e.target.closest(".play[data-src]");
    if (!b) return;
    e.preventDefault();
    var was = current();
    if (was === b) {
      if (audio.paused) audio.play(); else audio.pause();
      return;
    }
    audio.pause();
    reset(was);
    audio.src = b.dataset.src;
    audio.play();
  });
  audio.addEventListener("play", function () { document.dispatchEvent(new CustomEvent("player:stop")); });

  var sseOnce = false;
  document.addEventListener("htmx:sse:after:connection", function (e) {
    if (sseOnce) {
      (e.target.dataset.topics || "").split(" ").forEach(function (t) { if (t) htmx.trigger(document.body, t); });
    }
    sseOnce = true;
  });
  document.addEventListener("player:play", function () { audio.pause(); });

  ["play", "pause", "timeupdate", "loadedmetadata", "ended"].forEach(function (ev) {
    audio.addEventListener(ev, paint);
  });
  audio.addEventListener("ended", function () { reset(current()); audio.currentTime = 0; });
  document.addEventListener("htmx:after:swap", paint);
})();
