(function () {
  "use strict";

  var VIEW_STORAGE_KEY = "naopad_view";

  function getSavedView() {
    try {
      var v = localStorage.getItem(VIEW_STORAGE_KEY);
      if (v === "tree" || v === "list") return v;
    } catch (_) {}
    return document.body.dataset.view || "list";
  }

  function setSavedView(view) {
    var v = view === "tree" ? "tree" : "list";
    document.body.dataset.view = v;
    try {
      localStorage.setItem(VIEW_STORAGE_KEY, v);
    } catch (_) {}
    document.cookie =
      "naopad_view=" + v + "; path=/; max-age=31536000; SameSite=Strict";
    document.querySelectorAll("[data-view-tab]").forEach(function (btn) {
      btn.classList.toggle("active", btn.dataset.viewTab === v);
    });
  }

  window.naoPadView = getSavedView;

  // View toggle tabs (Recentes / Árvore)
  document.querySelectorAll("[data-view-tab]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var nextView = btn.dataset.viewTab;
      setSavedView(nextView);
      var searchInput = document.getElementById("search-input");
      if (searchInput && searchInput.value.trim() !== "") {
        searchInput.value = "";
      }
    });
  });

  // Quick path navigation forms (sidebar + home)
  document.querySelectorAll("[data-goto-form]").forEach(function (form) {
    form.addEventListener("submit", function (e) {
      e.preventDefault();
      var input = form.querySelector("input");
      if (!input) return;
      var raw = input.value.trim().replace(/^\/+|\/+$/g, "");
      if (!raw) return;
      var encoded = raw
        .split("/")
        .filter(Boolean)
        .map(encodeURIComponent)
        .join("/");
      if (!encoded) return;
      window.location.href = "/" + encoded;
    });
  });

  // Mobile sidebar drawer
  var sidebar = document.getElementById("sidebar");
  var backdrop = document.getElementById("sidebar-backdrop");
  var menuBtn = document.getElementById("mobile-menu-btn");

  function setSidebarOpen(open) {
    if (!sidebar || !backdrop) return;
    sidebar.classList.toggle("open", open);
    backdrop.classList.toggle("open", open);
  }

  if (menuBtn) {
    menuBtn.addEventListener("click", function () {
      setSidebarOpen(!sidebar.classList.contains("open"));
    });
  }
  if (backdrop) {
    backdrop.addEventListener("click", function () {
      setSidebarOpen(false);
    });
  }

  // Global keyboard shortcut: Cmd/Ctrl + K focuses search
  document.addEventListener("keydown", function (e) {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
      e.preventDefault();
      setSidebarOpen(true);
      var searchInput = document.getElementById("search-input");
      if (searchInput) {
        searchInput.focus();
        searchInput.select();
      }
    }
  });

  // Editor autosave with debounce
  var editor = document.getElementById("note-editor");
  var statusEl = document.getElementById("save-status");
  var deleteBtn = document.getElementById("delete-note-btn");

  if (editor) {
    var notePath = editor.dataset.notePath;
    var saveUrl =
      "/_api/notes/" +
      notePath
        .split("/")
        .map(encodeURIComponent)
        .join("/");
    var lastSavedContent = editor.value;
    var debounceTimer = null;
    var inFlight = false;
    var pendingSave = false;

    function setStatus(text, stateClass) {
      if (!statusEl) return;
      statusEl.textContent = text;
      statusEl.className = "save-status" + (stateClass ? " " + stateClass : "");
    }

    function refreshSidebar() {
      var searchInput = document.getElementById("search-input");
      if (searchInput && searchInput.value.trim() !== "") {
        htmx.trigger(searchInput, "search");
      } else {
        document.body.dispatchEvent(new CustomEvent("notesUpdated"));
      }
    }

    function formatTime(iso) {
      try {
        var d = new Date(iso);
        return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
      } catch (_) {
        return "";
      }
    }

    async function saveNow(keepalive) {
      if (debounceTimer) {
        clearTimeout(debounceTimer);
        debounceTimer = null;
      }

      var content = editor.value;
      if (content === lastSavedContent) {
        return;
      }

      if (inFlight && !keepalive) {
        pendingSave = true;
        return;
      }

      inFlight = true;
      setStatus("Salvando…", "saving");

      try {
        var res = await fetch(saveUrl, {
          method: "PUT",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ content: content }),
          keepalive: Boolean(keepalive),
        });

        if (res.status === 401) {
          setStatus("Sessão expirada — faça login novamente", "error");
          return;
        }
        if (!res.ok) {
          setStatus("Erro ao salvar", "error");
          return;
        }

        var data = await res.json();
        lastSavedContent = content;
        if (data.title) {
          document.title = data.title + " · nao-pad";
        }
        if (deleteBtn) {
          deleteBtn.hidden = false;
        }
        var t = data.updated_at ? formatTime(data.updated_at) : "";
        setStatus(t ? "Salvo · " + t : "Salvo", "saved");
        refreshSidebar();
      } catch (_) {
        setStatus("Sem conexão — tentando novamente ao editar", "error");
      } finally {
        inFlight = false;
        if (pendingSave) {
          pendingSave = false;
          saveNow(false);
        }
      }
    }

    editor.addEventListener("input", function () {
      if (editor.value === lastSavedContent) {
        setStatus("Salvo", "saved");
        return;
      }
      setStatus("Alterações pendentes…", "");
      if (debounceTimer) clearTimeout(debounceTimer);
      debounceTimer = setTimeout(function () {
        saveNow(false);
      }, 500);
    });

    // Cmd/Ctrl + S saves immediately
    editor.addEventListener("keydown", function (e) {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
        e.preventDefault();
        saveNow(false);
      }
    });

    // Flush unsaved changes when leaving/hiding the tab
    document.addEventListener("visibilitychange", function () {
      if (document.visibilityState === "hidden" && editor.value !== lastSavedContent) {
        saveNow(true);
      }
    });
    window.addEventListener("pagehide", function () {
      if (editor.value !== lastSavedContent) {
        saveNow(true);
      }
    });

    // Delete note button
    if (deleteBtn) {
      deleteBtn.addEventListener("click", async function () {
        if (!window.confirm("Excluir a nota /" + notePath + "?")) {
          return;
        }
        try {
          var res = await fetch(saveUrl, { method: "DELETE" });
          if (res.status === 401) {
            window.location.href = "/login";
            return;
          }
          if (!res.ok) {
            setStatus("Erro ao excluir nota", "error");
            return;
          }
          window.location.href = "/";
        } catch (_) {
          setStatus("Erro ao excluir nota", "error");
        }
      });
    }
  }
})();
