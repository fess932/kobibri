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

(function () {
  var maxBytes = 20 << 20, minW = 300, minH = 400, sharpH = 1000, outW = 1200, wholeMax = 1800;

  function note(form, text, kind) {
    var p = form.querySelector("[data-cover-note]");
    if (!p.dataset.hint) p.dataset.hint = p.textContent;
    p.textContent = text || p.dataset.hint;
    p.classList.toggle("is-bad", kind === "bad");
    p.classList.toggle("is-warn", kind === "warn");
  }

  function fail(form, text) {
    form._crop = null;
    form.querySelector(".cover-stage").hidden = true;
    form.querySelector("[type=submit]").disabled = true;
    note(form, text, "bad");
  }

  function aspect(form) { return parseFloat(form.querySelector("[data-cover-shape]").value) || 0; }

  function layout(form) {
    var c = form._crop, canvas = form.querySelector("canvas"), a = aspect(form);
    canvas.width = 480;
    canvas.height = Math.round(a ? 480 / a : 480 * c.img.naturalHeight / c.img.naturalWidth);
    form.querySelector("[data-cover-zoom]").disabled = !a;
    if (!a) c.zoom = 1;
    c.x = canvas.width / 2;
    c.y = canvas.height / 2;
    draw(form);
  }

  function scale(form) {
    var c = form._crop, canvas = form.querySelector("canvas");
    var fit = Math.max(canvas.width / c.img.naturalWidth, canvas.height / c.img.naturalHeight);
    return fit * c.zoom;
  }

  function draw(form) {
    var c = form._crop, canvas = form.querySelector("canvas"), ctx = canvas.getContext("2d");
    var s = scale(form), w = c.img.naturalWidth * s, h = c.img.naturalHeight * s;
    c.x = Math.min(w / 2, Math.max(canvas.width - w / 2, c.x));
    c.y = Math.min(h / 2, Math.max(canvas.height - h / 2, c.y));
    ctx.clearRect(0, 0, canvas.width, canvas.height);
    ctx.drawImage(c.img, c.x - w / 2, c.y - h / 2, w, h);
    var used = aspect(form) ? canvas.height / s : c.img.naturalHeight;
    if (used < sharpH) note(form, form.dataset.lowRes, "warn");
    else note(form);
  }

  function load(form, file) {
    if (!file) return;
    if (file.size > maxBytes) return fail(form, form.dataset.tooBig);
    var img = new Image();
    img.onerror = function () { fail(form, form.dataset.notImage); };
    img.onload = function () {
      if (img.naturalWidth < minW || img.naturalHeight < minH) return fail(form, form.dataset.tooSmall);
      form._crop = { img: img, zoom: 1, x: 0, y: 0 };
      form.querySelector("[data-cover-zoom]").value = 1;
      form.querySelector(".cover-stage").hidden = false;
      form.querySelector("[type=submit]").disabled = false;
      layout(form);
    };
    img.src = URL.createObjectURL(file);
  }

  function zoom(form, z) {
    var c = form._crop;
    if (!c || !aspect(form)) return;
    c.zoom = Math.min(4, Math.max(1, z));
    form.querySelector("[data-cover-zoom]").value = c.zoom;
    draw(form);
  }

  function render(form) {
    var c = form._crop, canvas = form.querySelector("canvas"), a = aspect(form), out = document.createElement("canvas");
    var iw = c.img.naturalWidth, ih = c.img.naturalHeight;
    if (a) {
      var s = scale(form);
      out.width = outW;
      out.height = Math.round(outW / a);
      out.getContext("2d").drawImage(c.img,
        (iw * s / 2 - c.x) / s, (ih * s / 2 - c.y) / s, canvas.width / s, canvas.height / s,
        0, 0, out.width, out.height);
    } else {
      var f = Math.min(1, wholeMax / Math.max(iw, ih));
      out.width = Math.round(iw * f);
      out.height = Math.round(ih * f);
      out.getContext("2d").drawImage(c.img, 0, 0, out.width, out.height);
    }
    return new Promise(function (done) { out.toBlob(done, "image/jpeg", 0.9); });
  }

  document.addEventListener("click", function (e) {
    var open = e.target.closest("[data-cover-open]");
    if (open) document.getElementById(open.dataset.coverOpen).showModal();
    var close = e.target.closest("[data-cover-close]");
    if (close) close.closest("dialog").close();
  });

  document.addEventListener("change", function (e) {
    var form = e.target.closest("[data-cover-form]");
    if (!form) return;
    if (e.target.type === "file") load(form, e.target.files[0]);
    else if (e.target.matches("[data-cover-shape]") && form._crop) layout(form);
  });

  document.addEventListener("input", function (e) {
    if (e.target.matches("[data-cover-zoom]")) zoom(e.target.closest("[data-cover-form]"), parseFloat(e.target.value));
  });

  document.addEventListener("wheel", function (e) {
    var form = e.target.closest("[data-cover-form]");
    if (!form || e.target.tagName !== "CANVAS" || !form._crop) return;
    e.preventDefault();
    zoom(form, form._crop.zoom * Math.exp(-e.deltaY * 0.002));
  }, { passive: false });

  var drag = null;
  document.addEventListener("pointerdown", function (e) {
    var form = e.target.closest("[data-cover-form]");
    if (!form || e.target.tagName !== "CANVAS" || !form._crop) return;
    e.target.setPointerCapture(e.pointerId);
    drag = { form: form, x: e.clientX, y: e.clientY, k: e.target.width / e.target.clientWidth };
  });
  document.addEventListener("pointermove", function (e) {
    if (!drag) return;
    var c = drag.form._crop;
    c.x += (e.clientX - drag.x) * drag.k;
    c.y += (e.clientY - drag.y) * drag.k;
    drag.x = e.clientX;
    drag.y = e.clientY;
    draw(drag.form);
  });
  document.addEventListener("pointerup", function () { drag = null; });
  document.addEventListener("pointercancel", function () { drag = null; });

  document.addEventListener("submit", function (e) {
    var form = e.target.closest("[data-cover-form]");
    if (!form || !form._crop) return;
    e.preventDefault();
    var button = form.querySelector("[type=submit]");
    button.disabled = true;
    render(form).then(function (blob) {
      var data = new FormData(form);
      data.set("cover", blob, "cover.jpg");
      return fetch(form.action, { method: "POST", body: data, credentials: "same-origin" });
    }).then(function (res) {
      location.href = res.url;
    }).catch(function () {
      button.disabled = false;
    });
  });
})();

// Keep the navigation visible when JavaScript is unavailable.
document.documentElement.classList.add("has-js");
document.addEventListener("click", function (event) {
  var toggle = event.target.closest(".menu-toggle");
  if (toggle) toggle.setAttribute("aria-expanded", toggle.getAttribute("aria-expanded") !== "true");
});
document.addEventListener("keydown", function (event) {
  if (event.key !== "Escape") return;
  var toggle = document.querySelector('.menu-toggle[aria-expanded="true"]');
  if (toggle && toggle.offsetWidth) {
    toggle.setAttribute("aria-expanded", "false");
    toggle.focus();
  }
});
