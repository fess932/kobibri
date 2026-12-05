"use strict";

(function () {
  var flashParams = ["ok", "err"];
  var refreshTimer = 0;
  var inflight = null;

  function cleanURL(href) {
    var u = new URL(href, location.href);
    flashParams.forEach(function (p) { u.searchParams.delete(p); });
    return u.pathname + (u.search === "?" ? "" : u.search) + u.hash;
  }

  function sameOrigin(u) { return u.origin === location.origin; }

  function boostable(u) {
    if (!sameOrigin(u)) return false;
    var p = u.pathname;
    if (/^\/(static|kobo|opds|api)\//.test(p) || /^\/opds$/.test(p)) return false;
    if (/^\/books\/[^/]+\/(download|cover|read\/|page\/)/.test(p)) return false;
    return !/\.[a-z0-9]{2,5}$/i.test(p);
  }

  function setLoading(on) {
    document.documentElement.classList.toggle("is-loading", on);
  }

  function swap(html, url, opts) {
    var doc = new DOMParser().parseFromString(html, "text/html");
    var keepScroll = opts.keepScroll ? window.scrollY : null;
    document.title = doc.title;
    document.documentElement.lang = doc.documentElement.lang;
    document.body.replaceWith(doc.body);
    var shown = cleanURL(url);
    if (opts.push && shown !== location.pathname + location.search + location.hash) {
      history.pushState({ boosted: true }, "", shown);
    } else {
      history.replaceState({ boosted: true }, "", shown);
    }
    window.scrollTo(0, keepScroll === null ? 0 : keepScroll);
    var target = document.querySelector("[autofocus]") || document.querySelector(".note[role=alert]");
    if (target && target.focus) target.focus({ preventScroll: true });
    enhance();
  }

  function go(url, init, opts) {
    if (inflight) inflight.abort();
    var ctl = new AbortController();
    inflight = ctl;
    init = init || {};
    init.signal = ctl.signal;
    init.credentials = "same-origin";
    setLoading(true);
    return fetch(url, init).then(function (res) {
      var type = res.headers.get("Content-Type") || "";
      if (type.indexOf("text/html") !== 0) {
        ctl.abort();
        location.assign(res.url);
        return;
      }
      return res.text().then(function (html) {
        var from = new URL(location.href);
        var to = new URL(res.url);
        opts.keepScroll = opts.keepScroll || (from.pathname === to.pathname && init.method === "POST");
        swap(html, res.url, opts);
      });
    }).catch(function (err) {
      if (err.name === "AbortError") return;
      location.assign(url);
    }).finally(function () {
      if (inflight === ctl) {
        inflight = null;
        setLoading(false);
      }
    });
  }

  document.addEventListener("click", function (e) {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    var a = e.target.closest("a[href]");
    if (!a || a.target || a.hasAttribute("download") || a.dataset.native !== undefined) return;
    var u = new URL(a.href, location.href);
    if (!boostable(u)) return;
    if (u.pathname === location.pathname && u.search === location.search && u.hash) return;
    e.preventDefault();
    go(u.href, { method: "GET" }, { push: true });
  });

  document.addEventListener("submit", function (e) {
    if (e.defaultPrevented) return;
    var form = e.target;
    var submitter = e.submitter;
    var ask = form.dataset.confirm || (submitter && submitter.dataset.confirm);
    if (ask && !confirm(ask)) {
      e.preventDefault();
      return;
    }
    if (form.dataset.native !== undefined || form.target) return;
    var method = (form.getAttribute("method") || "get").toUpperCase();
    var action = new URL(form.getAttribute("action") || location.href, location.href);
    if (!boostable(action)) return;
    var data = formData(form, submitter);
    e.preventDefault();

    if (submitter) {
      submitter.setAttribute("aria-busy", "true");
      submitter.disabled = true;
    }
    form.setAttribute("aria-busy", "true");
    var stopNote = busyNote(form);

    var done;
    if (method === "GET") {
      action.search = new URLSearchParams(data).toString();
      done = go(action.href, { method: "GET" }, { push: true });
    } else {
      var enctype = form.getAttribute("enctype") || "";
      var body = enctype === "multipart/form-data" ? data : new URLSearchParams(data);
      done = go(action.href, { method: "POST", body: body }, { push: true });
    }
    done.finally(function () {
      stopNote();
      if (!document.body.contains(form)) return;
      form.removeAttribute("aria-busy");
      if (submitter) {
        submitter.disabled = false;
        submitter.removeAttribute("aria-busy");
      }
    });
  });

  function busyNote(form) {
    var text = form.dataset.busyNote;
    if (!text) return function () {};
    var note = document.createElement("p");
    note.className = "busy-note";
    note.setAttribute("role", "status");
    var started = Date.now();
    var tick = function () {
      note.textContent = text + " " + Math.round((Date.now() - started) / 1000) + " s";
    };
    tick();
    var timer = setInterval(tick, 1000);
    var row = form.querySelector(".form-row");
    (row || form).insertAdjacentElement(row ? "afterend" : "beforeend", note);
    return function () {
      clearInterval(timer);
      note.remove();
    };
  }

  function formData(form, submitter) {
    try {
      return new FormData(form, submitter);
    } catch (_) {
      var data = new FormData(form);
      if (submitter && submitter.name) data.append(submitter.name, submitter.value);
      return data;
    }
  }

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

  window.addEventListener("popstate", function () {
    go(location.href, { method: "GET" }, { push: false });
  });

  function enhance() {
    clearTimeout(refreshTimer);
    var auto = document.querySelector("[data-refresh]");
    if (auto) {
      var every = parseInt(auto.dataset.refresh, 10) * 1000 || 5000;
      refreshTimer = setTimeout(function () {
        if (document.hidden || inflight) {
          enhance();
          return;
        }
        refreshLive();
      }, every);
    }
  }

  function editing() {
    var el = document.activeElement;
    return !!(el && el.matches("input, select, textarea")) || !!document.querySelector("details[open]");
  }

  function liveIDs(root) {
    return Array.prototype.map.call(root.querySelectorAll("[data-live]"), function (el) { return el.id; }).join(" ");
  }

  function refreshLive() {
    var here = location.href;
    fetch(here.split("#")[0], { credentials: "same-origin" }).then(function (res) {
      var type = res.headers.get("Content-Type") || "";
      if (!res.ok || type.indexOf("text/html") !== 0 || res.url !== here.split("#")[0]) throw new Error("full");
      return res.text();
    }).then(function (html) {
      if (location.href !== here || inflight) return;
      var doc = new DOMParser().parseFromString(html, "text/html");
      if (liveIDs(doc) !== liveIDs(document)) {
        if (!editing()) swap(html, here, { push: false, keepScroll: true });
        else enhance();
        return;
      }
      document.querySelectorAll("[data-live]").forEach(function (el) {
        var fresh = doc.getElementById(el.id);
        if (fresh && fresh.innerHTML !== el.innerHTML) el.innerHTML = fresh.innerHTML;
      });
      enhance();
    }).catch(function () {
      if (location.href !== here || inflight) return;
      if (editing()) enhance();
      else go(here, { method: "GET" }, { push: false, keepScroll: true });
    });
  }

  history.replaceState({ boosted: true }, "", cleanURL(location.href));
  enhance();
})();
