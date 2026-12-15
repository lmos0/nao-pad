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

    var FORMAT_SHORTCUTS = {
      b: { prefix: "**", suffix: "**" },
      u: { prefix: "<u>", suffix: "</u>" },
    };

    function isWrappedBy(text, prefix, suffix) {
      if (text.length < prefix.length + suffix.length) return false;
      if (!text.startsWith(prefix) || !text.endsWith(suffix)) return false;
      var inner = text.slice(prefix.length, text.length - suffix.length);
      if (prefix === suffix) {
        return inner.indexOf(prefix) === -1;
      }
      return inner.indexOf(prefix) === -1 && inner.indexOf(suffix) === -1;
    }

    function toggleMultiParagraphFormat(text, prefix, suffix) {
      var parts = text.split(/(\r?\n[ \t]*\r?\n)/);
      var allWrapped = true;
      var hasContent = false;

      for (var i = 0; i < parts.length; i += 2) {
        var trimmed = parts[i].trim();
        if (!trimmed) continue;
        hasContent = true;
        if (!isWrappedBy(trimmed, prefix, suffix)) {
          allWrapped = false;
          break;
        }
      }
      if (!hasContent) return text;

      for (var j = 0; j < parts.length; j += 2) {
        var block = parts[j];
        if (!block.trim()) continue;
        var lead = block.match(/^\s*/)[0];
        var trail = block.match(/\s*$/)[0];
        var core = block.slice(lead.length, block.length - trail.length);
        if (allWrapped) {
          parts[j] = lead + core.slice(prefix.length, core.length - suffix.length) + trail;
        } else if (!isWrappedBy(core, prefix, suffix)) {
          parts[j] = lead + prefix + core + suffix + trail;
        }
      }
      return parts.join("");
    }

    function computeInlineFormatEdit(value, start, end, prefix, suffix) {
      var targetStart = start;
      var targetEnd = end;
      if (start !== end) {
        var rawSelected = value.slice(start, end);
        var leadLen = rawSelected.match(/^\s*/)[0].length;
        var trailLen = rawSelected.match(/\s*$/)[0].length;
        if (leadLen + trailLen < rawSelected.length) {
          targetStart = start + leadLen;
          targetEnd = end - trailLen;
        }
      }

      var selected = value.slice(targetStart, targetEnd);
      if (/\r?\n[ \t]*\r?\n/.test(selected)) {
        var multi = toggleMultiParagraphFormat(selected, prefix, suffix);
        return {
          replaceStart: targetStart,
          replaceEnd: targetEnd,
          replacement: multi,
          selectionStart: targetStart,
          selectionEnd: targetStart + multi.length,
        };
      }

      var before = value.slice(Math.max(0, targetStart - prefix.length), targetStart);
      var after = value.slice(targetEnd, targetEnd + suffix.length);
      if (before === prefix && after === suffix) {
        return {
          replaceStart: targetStart - prefix.length,
          replaceEnd: targetEnd + suffix.length,
          replacement: selected,
          selectionStart: targetStart - prefix.length,
          selectionEnd: targetEnd - prefix.length,
        };
      }

      if (isWrappedBy(selected, prefix, suffix)) {
        var unwrapped = selected.slice(prefix.length, selected.length - suffix.length);
        return {
          replaceStart: targetStart,
          replaceEnd: targetEnd,
          replacement: unwrapped,
          selectionStart: targetStart,
          selectionEnd: targetStart + unwrapped.length,
        };
      }

      return {
        replaceStart: targetStart,
        replaceEnd: targetEnd,
        replacement: prefix + selected + suffix,
        selectionStart: targetStart + prefix.length,
        selectionEnd: targetEnd + prefix.length,
      };
    }

    function applyTextareaEdit(textarea, edit) {
      var scrollTop = textarea.scrollTop;
      var expected =
        textarea.value.slice(0, edit.replaceStart) +
        edit.replacement +
        textarea.value.slice(edit.replaceEnd);

      textarea.focus();
      textarea.setSelectionRange(edit.replaceStart, edit.replaceEnd);

      var applied = false;
      try {
        if (edit.replacement === "") {
          applied = document.execCommand("delete");
        } else {
          applied = document.execCommand("insertText", false, edit.replacement);
        }
      } catch (_) {
        applied = false;
      }

      if (!applied || textarea.value !== expected) {
        textarea.setRangeText(edit.replacement, edit.replaceStart, edit.replaceEnd);
        textarea.dispatchEvent(new Event("input", { bubbles: true }));
      }

      textarea.setSelectionRange(edit.selectionStart, edit.selectionEnd);
      textarea.scrollTop = scrollTop;
    }

    // Editor shortcuts: Cmd/Ctrl + S (save), Cmd/Ctrl + B (bold), Cmd/Ctrl + U (underline)
    editor.addEventListener("keydown", function (e) {
      if (e.isComposing || !(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) {
        return;
      }
      var key = e.key.toLowerCase();
      if (key === "s") {
        e.preventDefault();
        saveNow(false);
        return;
      }
      var format = FORMAT_SHORTCUTS[key];
      if (format) {
        e.preventDefault();
        var edit = computeInlineFormatEdit(
          editor.value,
          editor.selectionStart,
          editor.selectionEnd,
          format.prefix,
          format.suffix
        );
        applyTextareaEdit(editor, edit);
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

    // Markdown preview toggle (Editar / Visualizar)
    var previewEl = document.getElementById("markdown-preview");
    var editBtn = document.getElementById("mode-edit-btn");
    var previewBtn = document.getElementById("mode-preview-btn");

    function setEditorMode(mode) {
      var isPreview = mode === "preview";
      editor.hidden = isPreview;
      if (previewEl) previewEl.hidden = !isPreview;
      if (editBtn) editBtn.classList.toggle("active", !isPreview);
      if (previewBtn) previewBtn.classList.toggle("active", isPreview);
      document.cookie =
        "naopad_mode=" +
        (isPreview ? "preview" : "edit") +
        "; path=/; max-age=31536000; SameSite=Strict";
      if (!isPreview) {
        editor.focus();
      }
    }

    function toggleMarkdownTask(text, targetIndex, checked) {
      var lines = text.split("\n");
      var inFence = false;
      var taskIdx = 0;
      var taskRe = /^(\s*(?:[-*+]|\d+[.)])\s+\[)([ xX])(\])/;

      for (var i = 0; i < lines.length; i++) {
        var trimmed = lines[i].trim();
        if (trimmed.startsWith("```") || trimmed.startsWith("~~~")) {
          inFence = !inFence;
          continue;
        }
        if (inFence) continue;
        if (taskRe.test(lines[i])) {
          if (taskIdx === targetIndex) {
            lines[i] = lines[i].replace(taskRe, "$1" + (checked ? "x" : " ") + "$3");
            break;
          }
          taskIdx++;
        }
      }
      return lines.join("\n");
    }

    function enhancePreviewCheckboxes() {
      if (!previewEl) return;
      var boxes = previewEl.querySelectorAll('input[type="checkbox"]');
      boxes.forEach(function (box, idx) {
        box.disabled = false;
        box.addEventListener("change", function () {
          editor.value = toggleMarkdownTask(editor.value, idx, box.checked);
          saveNow(false);
        });
      });
    }

    if (editBtn && previewBtn && previewEl) {
      editBtn.addEventListener("click", function () {
        setEditorMode("edit");
      });

      previewBtn.addEventListener("click", function () {
        setEditorMode("preview");
      });

      previewEl.addEventListener("htmx:afterSwap", enhancePreviewCheckboxes);
      enhancePreviewCheckboxes();

      // Cmd/Ctrl + E toggles Edit / Markdown Preview
      document.addEventListener("keydown", function (e) {
        if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "e") {
          e.preventDefault();
          if (previewEl.hidden) {
            previewBtn.click();
          } else {
            editBtn.click();
          }
        }
      });
    }
  }
})();
