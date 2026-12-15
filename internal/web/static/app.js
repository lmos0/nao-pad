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

    // Image paste (Cmd/Ctrl + V) and drag & drop upload
    var MAX_IMAGE_BYTES = 5 * 1024 * 1024;
    var ALLOWED_IMAGE_TYPES = {
      "image/png": true,
      "image/jpeg": true,
      "image/webp": true,
      "image/gif": true,
    };
    var IMAGE_FILENAME_RE = /^[^\r\n]+\.(?:png|jpe?g|webp|gif)$/i;
    var uploadSeq = 0;

    function looksLikeImageFilename(text) {
      return IMAGE_FILENAME_RE.test(text.trim());
    }

    function sanitizeImageAlt(filename) {
      if (!filename) return "imagem";
      var base = filename.replace(/\.[^.]+$/, "").trim();
      var lower = base.toLowerCase();
      if (!base || lower === "image" || lower === "blob" || lower === "pasted image") {
        return "imagem";
      }
      var cleaned = base.replace(/[\[\]()\r\n]/g, "").trim();
      return cleaned || "imagem";
    }

    function extractClipboardImages(clipboardData) {
      if (!clipboardData) return [];
      var images = [];
      if (clipboardData.items) {
        for (var i = 0; i < clipboardData.items.length; i++) {
          var item = clipboardData.items[i];
          if (item.kind === "file" && item.type && item.type.indexOf("image/") === 0) {
            var file = item.getAsFile();
            if (file) images.push(file);
          }
        }
      }
      if (images.length === 0 && clipboardData.files) {
        for (var j = 0; j < clipboardData.files.length; j++) {
          var f = clipboardData.files[j];
          if (f.type && f.type.indexOf("image/") === 0) {
            images.push(f);
          }
        }
      }
      return images;
    }

    function replacePlaceholderInEditor(placeholder, replacement) {
      var idx = editor.value.indexOf(placeholder);
      if (idx === -1) return;

      var curStart = editor.selectionStart;
      var curEnd = editor.selectionEnd;
      var placeholderEnd = idx + placeholder.length;
      var delta = replacement.length - placeholder.length;
      var nextStart = curStart;
      var nextEnd = curEnd;

      if (curStart >= idx && curEnd <= placeholderEnd) {
        nextStart = idx + replacement.length;
        nextEnd = nextStart;
      } else {
        if (curStart > placeholderEnd) nextStart = curStart + delta;
        if (curEnd > placeholderEnd) nextEnd = curEnd + delta;
      }

      applyTextareaEdit(editor, {
        replaceStart: idx,
        replaceEnd: placeholderEnd,
        replacement: replacement,
        selectionStart: Math.max(0, nextStart),
        selectionEnd: Math.max(0, nextEnd),
      });
    }

    function validateClientImageFile(file) {
      var mime = (file.type || "").toLowerCase();
      if (mime && !ALLOWED_IMAGE_TYPES[mime]) {
        return "Formato não suportado (use PNG, JPEG, WebP ou GIF)";
      }
      if (typeof file.size === "number" && file.size > MAX_IMAGE_BYTES) {
        return "Imagem excede o limite de 5 MB";
      }
      return "";
    }

    async function uploadSingleImage(file, addLeadingNewline) {
      var validationError = validateClientImageFile(file);
      if (validationError) {
        setStatus(validationError, "error");
        return false;
      }

      var token = "upload-" + ++uploadSeq + "-" + Date.now();
      var placeholder = "![Enviando imagem…](" + token + ")";
      var prefix = addLeadingNewline ? "\n" : "";
      var start = editor.selectionStart;
      var end = editor.selectionEnd;

      applyTextareaEdit(editor, {
        replaceStart: start,
        replaceEnd: end,
        replacement: prefix + placeholder,
        selectionStart: start + prefix.length + placeholder.length,
        selectionEnd: start + prefix.length + placeholder.length,
      });
      setStatus("Enviando imagem…", "saving");

      var formData = new FormData();
      formData.append("image", file, file.name || "imagem.png");
      formData.append("note_path", notePath);

      try {
        var res = await fetch("/_api/images", {
          method: "POST",
          body: formData,
        });

        if (res.status === 401) {
          replacePlaceholderInEditor(placeholder, "");
          setStatus("Sessão expirada — faça login novamente", "error");
          return false;
        }
        if (!res.ok) {
          replacePlaceholderInEditor(placeholder, "");
          var message = "Erro ao enviar imagem";
          try {
            var errPayload = await res.json();
            if (errPayload && errPayload.error) {
              message = errPayload.error;
            }
          } catch (_) {}
          setStatus(message, "error");
          return false;
        }

        var data = await res.json();
        var alt = sanitizeImageAlt(file.name);
        replacePlaceholderInEditor(placeholder, "![" + alt + "](" + data.url + ")");
        return true;
      } catch (_) {
        replacePlaceholderInEditor(placeholder, "");
        setStatus("Sem conexão ao enviar imagem", "error");
        return false;
      }
    }

    async function uploadImageFiles(files) {
      var uploadedAny = false;
      for (var i = 0; i < files.length; i++) {
        var ok = await uploadSingleImage(files[i], i > 0);
        if (ok) uploadedAny = true;
      }
      if (uploadedAny) {
        await saveNow(false);
      }
    }

    editor.addEventListener("paste", function (e) {
      var imageFiles = extractClipboardImages(e.clipboardData);
      if (imageFiles.length === 0) return;

      var plainText = e.clipboardData ? e.clipboardData.getData("text/plain") || "" : "";
      if (plainText.trim() !== "" && !looksLikeImageFilename(plainText)) {
        return;
      }

      e.preventDefault();
      uploadImageFiles(imageFiles);
    });

    function hasFileTransfer(e) {
      if (!e.dataTransfer || !e.dataTransfer.types) return false;
      for (var i = 0; i < e.dataTransfer.types.length; i++) {
        if (e.dataTransfer.types[i] === "Files") return true;
      }
      return false;
    }

    var dragDepth = 0;

    editor.addEventListener("dragenter", function (e) {
      if (!hasFileTransfer(e)) return;
      e.preventDefault();
      dragDepth++;
      editor.classList.add("drag-over");
    });

    editor.addEventListener("dragover", function (e) {
      if (!hasFileTransfer(e)) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = "copy";
      editor.classList.add("drag-over");
    });

    editor.addEventListener("dragleave", function () {
      if (dragDepth > 0) dragDepth--;
      if (dragDepth === 0) {
        editor.classList.remove("drag-over");
      }
    });

    editor.addEventListener("drop", function (e) {
      dragDepth = 0;
      editor.classList.remove("drag-over");
      if (!hasFileTransfer(e)) return;
      e.preventDefault();

      var dropped = e.dataTransfer.files || [];
      var imageFiles = [];
      for (var i = 0; i < dropped.length; i++) {
        var f = dropped[i];
        var isImageMime = f.type && f.type.indexOf("image/") === 0;
        if (isImageMime || (!f.type && looksLikeImageFilename(f.name || ""))) {
          imageFiles.push(f);
        }
      }

      if (imageFiles.length === 0) {
        setStatus("Apenas imagens (PNG, JPEG, WebP ou GIF) são suportadas", "error");
        return;
      }
      uploadImageFiles(imageFiles);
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

    var MIN_IMAGE_DISPLAY_WIDTH = 80;

    function skipInlineCodeSpan(line, startPos) {
      var ticks = 0;
      while (startPos + ticks < line.length && line[startPos + ticks] === "`") {
        ticks++;
      }
      var i = startPos + ticks;
      while (i < line.length) {
        if (line[i] === "`") {
          var run = 0;
          while (i + run < line.length && line[i + run] === "`") {
            run++;
          }
          if (run === ticks) {
            return i + run;
          }
          i += run;
          continue;
        }
        i++;
      }
      return startPos + ticks;
    }

    function findClosingBracket(line, startPos) {
      var depth = 0;
      for (var i = startPos; i < line.length; i++) {
        if (line[i] === "\\") {
          i++;
          continue;
        }
        if (line[i] === "[") {
          depth++;
        } else if (line[i] === "]") {
          if (depth === 0) return i;
          depth--;
        }
      }
      return -1;
    }

    function findClosingParen(line, startPos) {
      var depth = 0;
      for (var i = startPos; i < line.length; i++) {
        if (line[i] === "\\") {
          i++;
          continue;
        }
        if (line[i] === "(") {
          depth++;
        } else if (line[i] === ")") {
          if (depth === 0) return i;
          depth--;
        }
      }
      return -1;
    }

    function updateMarkdownImageWidth(text, targetIndex, width) {
      var lines = text.split("\n");
      var inFence = false;
      var imgIdx = 0;

      for (var i = 0; i < lines.length; i++) {
        var line = lines[i];
        var trimmed = line.trim();
        if (trimmed.startsWith("```") || trimmed.startsWith("~~~")) {
          inFence = !inFence;
          continue;
        }
        if (inFence) continue;

        var pos = 0;
        while (pos < line.length) {
          if (line[pos] === "\\") {
            pos += 2;
            continue;
          }
          if (line[pos] === "`") {
            pos = skipInlineCodeSpan(line, pos);
            continue;
          }
          if (line[pos] === "!" && line[pos + 1] === "[") {
            var closeBracket = findClosingBracket(line, pos + 2);
            if (closeBracket !== -1 && line[closeBracket + 1] === "(") {
              var closeParen = findClosingParen(line, closeBracket + 2);
              if (closeParen !== -1) {
                if (imgIdx === targetIndex) {
                  var alt = line.slice(pos + 2, closeBracket);
                  var baseAlt = alt.replace(/\|\d+$/, "");
                  var nextAlt = width === null ? baseAlt : baseAlt + "|" + width;
                  lines[i] = line.slice(0, pos + 2) + nextAlt + line.slice(closeBracket);
                  return lines.join("\n");
                }
                imgIdx++;
                pos = closeParen + 1;
                continue;
              }
            }
          }
          pos++;
        }
      }
      return text;
    }

    function getPreviewMaxImageWidth() {
      var container = (previewEl && previewEl.querySelector(".md-preview")) || previewEl;
      if (!container) return 800;
      var styles = window.getComputedStyle ? window.getComputedStyle(container) : null;
      var padLeft = styles ? parseFloat(styles.paddingLeft) || 0 : 0;
      var padRight = styles ? parseFloat(styles.paddingRight) || 0 : 0;
      var inner = Math.floor(container.clientWidth - padLeft - padRight);
      return inner > MIN_IMAGE_DISPLAY_WIDTH ? inner : 800;
    }

    function attachResizableImage(img, idx) {
      var parent = img.parentNode;
      if (!parent || img.closest("a") || parent.classList.contains("md-img-frame")) {
        return;
      }

      var frame = document.createElement("span");
      frame.className = "md-img-frame";
      parent.insertBefore(frame, img);
      frame.appendChild(img);

      var badge = document.createElement("span");
      badge.className = "md-img-size-badge";
      badge.setAttribute("aria-hidden", "true");
      frame.appendChild(badge);

      var justResizedAt = 0;

      img.title = "Clique para abrir em tamanho original · Arraste os cantos para redimensionar";
      img.addEventListener("click", function () {
        if (Date.now() - justResizedAt < 250) return;
        window.open(img.src, "_blank", "noopener,noreferrer");
      });

      ["nw", "ne", "sw", "se"].forEach(function (corner) {
        var handle = document.createElement("button");
        handle.type = "button";
        handle.className = "md-img-handle md-img-handle-" + corner;
        handle.setAttribute("aria-label", "Redimensionar imagem");
        handle.title = "Arraste para redimensionar (duplo clique para restaurar)";
        handle.dataset.corner = corner;
        frame.appendChild(handle);

        var isLeft = corner === "nw" || corner === "sw";
        var isTop = corner === "nw" || corner === "ne";

        handle.addEventListener("click", function (e) {
          e.preventDefault();
          e.stopPropagation();
        });

        handle.addEventListener("dblclick", function (e) {
          e.preventDefault();
          e.stopPropagation();
          img.removeAttribute("width");
          img.style.width = "";
          editor.value = updateMarkdownImageWidth(editor.value, idx, null);
          saveNow(false);
        });

        handle.addEventListener("pointerdown", function (e) {
          if (e.pointerType === "mouse" && e.button !== 0) return;
          e.preventDefault();
          e.stopPropagation();

          var rect = img.getBoundingClientRect();
          var startWidth = rect.width || img.naturalWidth || 300;
          var startHeight = rect.height || img.naturalHeight || startWidth;
          var aspectRatio = startHeight > 0 ? startWidth / startHeight : 1;
          var startX = e.clientX;
          var startY = e.clientY;
          var maxWidth = getPreviewMaxImageWidth();
          var signX = isLeft ? -1 : 1;
          var signY = isTop ? -1 : 1;
          var currentWidth = Math.round(startWidth);
          var moved = false;

          if (handle.setPointerCapture) {
            try {
              handle.setPointerCapture(e.pointerId);
            } catch (_) {}
          }

          frame.classList.add("resizing");
          badge.textContent = currentWidth + "px";
          document.body.style.userSelect = "none";

          function onPointerMove(moveEvent) {
            var deltaX = (moveEvent.clientX - startX) * signX;
            var deltaY = (moveEvent.clientY - startY) * signY * aspectRatio;
            var delta = Math.abs(deltaX) >= Math.abs(deltaY) ? deltaX : deltaY;
            var nextWidth = Math.round(
              Math.min(maxWidth, Math.max(MIN_IMAGE_DISPLAY_WIDTH, startWidth + delta))
            );
            img.setAttribute("width", String(nextWidth));
            img.style.width = nextWidth + "px";
            badge.textContent = nextWidth + "px";
            currentWidth = nextWidth;
            moved = true;
          }

          function finishResize() {
            window.removeEventListener("pointermove", onPointerMove);
            window.removeEventListener("pointerup", finishResize);
            window.removeEventListener("pointercancel", finishResize);
            if (handle.releasePointerCapture) {
              try {
                handle.releasePointerCapture(e.pointerId);
              } catch (_) {}
            }
            frame.classList.remove("resizing");
            document.body.style.userSelect = "";

            if (moved && currentWidth !== Math.round(startWidth)) {
              justResizedAt = Date.now();
              editor.value = updateMarkdownImageWidth(editor.value, idx, currentWidth);
              saveNow(false);
            }
          }

          window.addEventListener("pointermove", onPointerMove);
          window.addEventListener("pointerup", finishResize);
          window.addEventListener("pointercancel", finishResize);
        });
      });
    }

    function enhancePreview() {
      if (!previewEl) return;
      var boxes = previewEl.querySelectorAll('input[type="checkbox"]');
      boxes.forEach(function (box, idx) {
        box.disabled = false;
        box.addEventListener("change", function () {
          editor.value = toggleMarkdownTask(editor.value, idx, box.checked);
          saveNow(false);
        });
      });

      var images = previewEl.querySelectorAll("img");
      images.forEach(function (img, idx) {
        attachResizableImage(img, idx);
      });
    }

    if (editBtn && previewBtn && previewEl) {
      editBtn.addEventListener("click", function () {
        setEditorMode("edit");
      });

      previewBtn.addEventListener("click", function () {
        setEditorMode("preview");
      });

      previewEl.addEventListener("htmx:afterSwap", enhancePreview);
      enhancePreview();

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
