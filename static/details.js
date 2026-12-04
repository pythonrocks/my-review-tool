// Details page keys: j/k next/previous point, c comment on the current point. Previous / Next links open their
// target, and "Files with points only" hides the other files of the diff. A point's restore icon puts the AI
// reviewer's comment back into its editor. The chat icon opens the chat panel; its close button hides it.
(function () {
  var current = null; // the point (list row or diff block) last moved to or clicked
  var focusAfterLoad = null; // the id of a textarea to focus once its point body has loaded

  function points() {
    return Array.prototype.slice.call(document.querySelectorAll("li.point, .inline[id^='d-']"));
  }
  function open(el) {
    var d = el.querySelector("details");
    if (d) d.open = true;
    current = el;
  }
  function textarea(el) {
    return el.querySelector("textarea");
  }

  document.addEventListener("keydown", function (e) {
    // Escape hides a keyboard-focused tooltip (.tip:focus-within)
    if (e.key === "Escape" && document.activeElement && document.activeElement.matches(".tip-btn, .tip [role='tooltip']")) {
      document.activeElement.blur();
      return;
    }
    if (e.ctrlKey || e.metaKey || e.altKey || e.target.closest("input, textarea, select, [contenteditable]")) return;
    if (e.key !== "j" && e.key !== "k" && e.key !== "c") return;
    var ps = points();
    if (!ps.length) return;
    var i = ps.indexOf(current);
    if (i < 0 && current && current.isConnected) {
      // current is a comment form or a deleted comment: start from the point before it
      for (i = ps.length - 1; i >= 0 && !(ps[i].compareDocumentPosition(current) & Node.DOCUMENT_POSITION_FOLLOWING); i--);
    }
    if (e.key === "c") {
      var el = i >= 0 ? current : ps[0];
      var d = el.querySelector("details");
      // a closed row with a lazy body is replaced when it loads, so focus the loaded textarea instead
      var lazy = d && !d.open && d.hasAttribute("hx-get") && !d.hasAttribute("data-loaded");
      open(el);
      el.scrollIntoView({ block: "nearest" });
      var ta = textarea(el);
      if (lazy && ta) focusAfterLoad = ta.id;
      else if (ta) ta.focus();
    } else {
      i = e.key === "j" ? Math.min(i + 1, ps.length - 1) : Math.max(i - 1, 0);
      open(ps[i]);
      ps[i].scrollIntoView({ block: "start" });
    }
    e.preventDefault();
  });

  // every request says which results the page shows, so the server refuses a write meant for older results (409)
  document.addEventListener("htmx:configRequest", function (e) {
    var f = e.detail.formData;
    if (!f.has("results") && !/[?&]results=/.test(e.detail.path)) f.set("results", document.body.dataset.results || "");
    // the update banner must not reload the page under an open dialog or text being typed
    // a closed dialog stays in #dialog-slot ("Back to review" only drops the open attribute), so check for an open one
    var active = document.activeElement;
    if (e.detail.elt.id === "update-slot" && (document.querySelector("#dialog-slot dialog[open]") || (active && active.tagName === "TEXTAREA"))) f.set("busy", "1");
  });

  // Re-run and Reload review answer with HX-Redirect; any error shows in the page's alert row instead.
  document.addEventListener("htmx:responseError", function (e) {
    var slot = document.getElementById("pending-error");
    if (!slot || !e.detail.elt.classList.contains("page-action")) return;
    var p = document.createElement("p"), span = document.createElement("span");
    p.className = "alert alert-error";
    span.textContent = (e.detail.xhr.responseText.trim() || "Error " + e.detail.xhr.status);
    p.appendChild(span);
    slot.replaceChildren(p);
  });

  // the chat panel shows its own 404 (an item not in the review results); the page config swaps no 404
  document.addEventListener("htmx:beforeSwap", function (e) {
    if (e.detail.xhr.status === 404 && e.detail.target && e.detail.target.id === "chat-panel") {
      e.detail.shouldSwap = true;
      e.detail.isError = false;
    }
  });

  // chat: the question shows at once as a pending turn; the server's panel replaces it (outerHTML swap)
  var chatPending = null, chatFocus = false;
  document.addEventListener("htmx:beforeRequest", function (e) {
    var form = e.detail.elt;
    if (!form.matches || !form.matches(".chat-form")) return;
    var ta = form.querySelector("textarea");
    if (!ta.value.trim()) {
      e.preventDefault(); // a blank question is not sent
      return;
    }
    var li = document.createElement("li"), q = document.createElement("p");
    li.className = "chat-pending";
    q.className = "chat-q";
    q.textContent = ta.value;
    li.appendChild(q);
    form.closest(".chat-panel").querySelector("ol.chat-turns").appendChild(li);
    ta.value = ""; // the form values were collected at configRequest, before this event
    chatPending = li;
    chatFocus = true;
  });
  document.addEventListener("htmx:afterRequest", function (e) {
    var li = chatPending;
    if (!li || !e.detail.elt.matches || !e.detail.elt.matches(".chat-form")) return;
    chatPending = null;
    if (!li.isConnected) return; // the response replaced the panel
    // no swap (transport failure or an unswapped status): keep the turn, mark it and give the text back
    chatFocus = false;
    var p = document.createElement("p"), span = document.createElement("span");
    p.className = "alert alert-error";
    span.textContent = "Not answered";
    p.appendChild(span);
    li.appendChild(p);
    var ta = li.closest(".chat-panel").querySelector(".chat-form textarea");
    if (ta && !ta.value) ta.value = li.querySelector(".chat-q").textContent;
  });

  document.addEventListener("htmx:load", function (e) {
    // the panel a chat POST brought in (not the GET that opens it): back to the question box
    if (chatFocus && e.target.id === "chat-panel") {
      chatFocus = false;
      var ta = e.target.querySelector(".chat-form textarea");
      if (ta) ta.focus();
    }
    // a swap replaced current (a comment form by its comment, a comment by "deleted"): follow it
    if (current && !current.isConnected && e.target.classList && e.target.classList.contains("inline")) current = e.target;
  });

  document.addEventListener("htmx:afterSwap", function (e) {
    if (e.target.tagName === "DETAILS") e.target.setAttribute("data-loaded", "");
    var ta = focusAfterLoad && document.getElementById(focusAfterLoad);
    if (ta && e.target.contains(ta)) {
      focusAfterLoad = null;
      ta.focus();
    }
  });

  document.addEventListener("click", function (e) {
    // Restore puts the AI reviewer's comment (the button's tooltip) back; the input event autosaves it via hx-trigger
    var restore = e.target.closest("button[data-restore]");
    var ta = restore && document.getElementById(restore.dataset.restore);
    if (ta) {
      ta.value = restore.parentNode.querySelector("[role='tooltip']").textContent;
      ta.dispatchEvent(new Event("input", { bubbles: true }));
    }
    // closing the chat only hides it; the session and its transcript stay
    var close = e.target.closest("[data-chat-close]");
    if (close) close.closest(".chat-panel").hidden = true;
    var p = e.target.closest("li.point, .inline");
    if (p) current = p;
    var nav = e.target.closest("a.point-nav");
    var target = nav && document.getElementById(nav.getAttribute("href").slice(1));
    if (target) open(target); // the browser follows the fragment and scrolls to it
  });

  var only = document.getElementById("files-with-points");
  function filter() {
    document.querySelectorAll(".file-list a[href^='#file-']").forEach(function (a) {
      var hide = only.checked && !a.querySelector(".pill");
      var file = document.getElementById(a.getAttribute("href").slice(1));
      a.style.display = hide ? "none" : "";
      if (file) file.style.display = hide ? "none" : "";
    });
    document.querySelectorAll(".file-list details.tree-dir").forEach(function (d) {
      d.hidden = only.checked && !d.querySelector("a .pill");
    });
  }
  if (only) {
    only.addEventListener("change", filter);
    filter(); // a checkbox the browser restored on Back
  }
})();
