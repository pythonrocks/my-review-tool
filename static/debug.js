// Reports JavaScript and htmx errors to /debug/js for the Debug page. It uses fetch, not htmx, and ignores its own
// failures (404 while Show debug data is off), so a report can never cause another one.
(() => {
  const send = (message, where) => {
    fetch("/debug/js", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ message: String(message || "error"), page: location.pathname, where: String(where || "") }),
    }).catch(() => {});
  };
  window.addEventListener("error", (e) => send(e.message, e.filename ? `${e.filename}:${e.lineno}` : ""));
  window.addEventListener("unhandledrejection", (e) => send((e.reason && e.reason.message) || e.reason, "unhandled rejection"));
  for (const type of ["htmx:responseError", "htmx:sendError", "htmx:swapError"]) {
    document.addEventListener(type, (e) => {
      const d = e.detail || {};
      const path = (d.pathInfo && d.pathInfo.requestPath) || (d.requestConfig && d.requestConfig.path) || "";
      send(type, `${path} ${d.xhr ? d.xhr.status : ""}`.trim());
    });
  }
})();
