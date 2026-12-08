const state = {
  interfaces: [],
  cameras: [],
  selectedIds: new Set(),
  scanning: false,
  busy: false,
  activeTab: 'tab-ip',
  ipMode: 'preserve_octet',
  searchQuery: '',
  brandFilter: 'all',
  activeSnapCamId: null,
  activeSnapBlobUrl: null,
  activeAuthCamId: null,
  projects: [],
  deletedProjects: {},
  customPresets: {},
  history: [],
  syncConfig: {
    authorName: '',
    dataFilePath: '',
    cloudMode: 'none',
    cloudUrl: '',
    cloudToken: '',
    includePasswords: false,
    autoSync: true
  },
  activeProjectId: null,
  editingProjectId: null
};

const el = (id) => document.getElementById(id);

function escapeHtml(value = '') {
  return String(value)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function showToast(msg, type = 'info') {
  const stack = el('toastStack');
  if (!stack) return;
  const toast = document.createElement('div');
  toast.className = `toast ${type === 'ok' ? 'toast-ok' : type === 'err' ? 'toast-err' : ''}`;
  toast.textContent = msg;
  stack.appendChild(toast);
  setTimeout(() => {
    toast.style.opacity = '0';
    toast.style.transform = 'translateY(8px)';
    toast.style.transition = 'opacity 180ms ease, transform 180ms ease';
    setTimeout(() => toast.remove(), 200);
  }, 3200);
}

function addLog(msg, type = 'info') {
  const box = el('logBox');
  const div = document.createElement('div');
  div.className = `log-${type}`;
  div.textContent = `[${new Date().toLocaleTimeString('vi-VN')}] ${msg}`;
  box.appendChild(div);
  box.scrollTop = box.scrollHeight;
}

// =========================================================================
// Theme (Light / Dark)
// =========================================================================
function applyTheme(theme) {
  const isDark = theme === 'dark';
  document.documentElement.setAttribute('data-theme', isDark ? 'dark' : 'light');
  el('iconThemeSun').classList.toggle('hidden', isDark);
  el('iconThemeMoon').classList.toggle('hidden', !isDark);
  try { localStorage.setItem('mtc-theme', isDark ? 'dark' : 'light'); } catch (_) {}
}

(() => {
  let saved = 'light';
  try {
    saved = localStorage.getItem('mtc-theme') || (window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
  } catch (_) {}
  applyTheme(saved);
})();

el('btnThemeToggle').addEventListener('click', () => {
  const cur = document.documentElement.getAttribute('data-theme');
  applyTheme(cur === 'dark' ? 'light' : 'dark');
});

// =========================================================================
// Shared Project Storage & Team Sync (Backend File + Optional Cloud)
// =========================================================================
function updateSyncStatusBadge(status) {
  const badge = el('syncStatusBadge');
  if (!badge || !status) return;
  if (status.error) {
    badge.className = 'pill pill-warn';
    badge.textContent = status.message || 'Ngoại tuyến';
    badge.title = status.error;
  } else if (status.cloudSynced) {
    badge.className = 'pill pill-on';
    badge.textContent = 'Cloud đã đồng bộ';
    badge.title = status.dataFilePath || '';
  } else {
    badge.className = 'pill pill-ok';
    badge.textContent = 'Lưu tệp dùng chung';
    badge.title = status.dataFilePath || '';
  }
}

function populateSyncConfigForm(cfg) {
  if (!cfg) return;
  state.syncConfig = { ...state.syncConfig, ...cfg };
  el('syncAuthorName').value = cfg.authorName || '';
  el('syncDataFilePath').value = cfg.dataFilePath || '';
  el('syncCloudMode').value = cfg.cloudMode || 'none';
  el('syncCloudUrl').value = cfg.cloudUrl || '';
  el('syncCloudToken').value = cfg.cloudToken || '';
  el('syncAutoSync').checked = cfg.autoSync !== false;
  el('syncIncludePass').checked = Boolean(cfg.includePasswords);
  el('syncCloudFields').classList.toggle('hidden', (cfg.cloudMode || 'none') === 'none');
}

el('syncCloudMode').addEventListener('change', () => {
  const mode = el('syncCloudMode').value;
  el('syncCloudFields').classList.toggle('hidden', mode === 'none');
  if (mode === 'firebase') {
    el('syncCloudUrl').placeholder = 'https://ten-du-an.firebaseio.com/mytoolcamera.json';
  } else if (mode === 'http') {
    el('syncCloudUrl').placeholder = 'https://api.congty.vn/mytoolcamera/data';
  }
});

function setProjectModalTab(tab) {
  const isSync = tab === 'sync';
  el('projModalTabList').classList.toggle('active', !isSync);
  el('projModalTabSync').classList.toggle('active', isSync);
  el('projModalPanelList').classList.toggle('hidden', isSync);
  el('projModalPanelSync').classList.toggle('hidden', !isSync);
}
el('projModalTabList').addEventListener('click', () => setProjectModalTab('list'));
el('projModalTabSync').addEventListener('click', () => setProjectModalTab('sync'));

function applySharedDataFromBackend(data, preserveCurrentWorkspace = false) {
  if (!data) return;
  state.projects = Array.isArray(data.projects) && data.projects.length > 0
    ? data.projects
    : [{ id: 'proj-default', name: 'Công trình mặc định', note: 'Hồ sơ mặc định', updatedAt: new Date().toISOString(), cameras: [] }];
  state.deletedProjects = data.deletedProjects || {};
  state.customPresets = data.presets || {};
  state.history = Array.isArray(data.history) ? data.history : [];

  let savedActive = state.activeProjectId;
  try {
    if (!savedActive) savedActive = localStorage.getItem('mtc-active-project-id');
  } catch (_) {}
  if (!state.projects.some((p) => p.id === savedActive)) {
    savedActive = state.projects[0].id;
  }
  state.activeProjectId = savedActive;

  renderProjectSelect();
  renderPresetSelect();
  renderHistory();
  if (!el('projectModal').classList.contains('hidden')) {
    renderProjectListInModal();
  }
  if (!preserveCurrentWorkspace) {
    const active = getActiveProject();
    if (active && (active.settings || (active.cameras && active.cameras.length))) {
      applyProjectToWorkspace(active, false);
    }
  }
}

async function persistSharedDataToBackend(silent = true) {
  try {
    const active = getActiveProject();
    if (active) {
      el('siteNameInput').value = active.name;
      try { localStorage.setItem('mtc-active-project-id', active.id); } catch (_) {}
    }
    const payload = {
      version: 1,
      updatedAt: new Date().toISOString(),
      projects: state.projects,
      deletedProjects: state.deletedProjects,
      presets: state.customPresets,
      history: state.history
    };
    const res = await apiPost('/api/storage/save', payload);
    if (res.syncConfig) populateSyncConfigForm(res.syncConfig);
    if (res.syncStatus) updateSyncStatusBadge(res.syncStatus);
    if (res.data) {
      applySharedDataFromBackend(res.data, true);
    }
    if (!silent && res.syncStatus) {
      showToast(res.syncStatus.message || 'Đã lưu dữ liệu dùng chung', res.syncStatus.error ? 'err' : 'ok');
    }
  } catch (err) {
    if (!silent) showToast(`Lỗi lưu tệp dùng chung: ${err.message}`, 'err');
    addLog(`Lỗi lưu dữ liệu chung: ${err.message}`, 'err');
  }
}

async function loadSharedStateFromBackend(syncCloud = true) {
  try {
    const res = await fetch(`/api/storage/state?sync=${syncCloud ? '1' : '0'}`);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const payload = await res.json();
    if (payload.syncConfig) populateSyncConfigForm(payload.syncConfig);
    if (payload.syncStatus) updateSyncStatusBadge(payload.syncStatus);

    // One-time migration from legacy browser localStorage if backend only has empty default
    const backendData = payload.data || {};
    const onlyEmptyDefault = Array.isArray(backendData.projects) &&
      backendData.projects.length === 1 &&
      backendData.projects[0].id === 'proj-default' &&
      (!backendData.projects[0].cameras || backendData.projects[0].cameras.length === 0);

    let migrated = false;
    if (onlyEmptyDefault) {
      try {
        const legacyProjects = JSON.parse(localStorage.getItem('mtc-projects') || 'null');
        const legacyPresets = JSON.parse(localStorage.getItem('mtc-presets') || 'null');
        const legacyHistory = JSON.parse(localStorage.getItem('mtc-history') || 'null');
        if ((Array.isArray(legacyProjects) && legacyProjects.length > 0) || legacyPresets || (Array.isArray(legacyHistory) && legacyHistory.length > 0)) {
          state.projects = Array.isArray(legacyProjects) && legacyProjects.length > 0 ? legacyProjects : backendData.projects;
          state.customPresets = legacyPresets || {};
          state.history = Array.isArray(legacyHistory) ? legacyHistory : [];
          migrated = true;
          await persistSharedDataToBackend(true);
          addLog('Đã tự động chuyển hồ sơ cũ từ trình duyệt sang tệp dữ liệu chung.', 'info');
        }
      } catch (_) {}
    }

    if (!migrated) {
      applySharedDataFromBackend(backendData, false);
    }
  } catch (err) {
    addLog(`Không tải được tệp dữ liệu chung: ${err.message}`, 'err');
    state.projects = [{ id: 'proj-default', name: 'Công trình mặc định', updatedAt: new Date().toISOString(), cameras: [] }];
    state.activeProjectId = 'proj-default';
    renderProjectSelect();
  }
}

async function triggerTeamSync(triggerBtn) {
  if (triggerBtn) triggerBtn.classList.add('is-loading');
  try {
    const res = await apiPost('/api/storage/sync', {});
    if (res.syncConfig) populateSyncConfigForm(res.syncConfig);
    if (res.syncStatus) updateSyncStatusBadge(res.syncStatus);
    if (res.data) {
      applySharedDataFromBackend(res.data, true);
    }
    const status = res.syncStatus || {};
    const ok = !status.error;
    addLog(status.message || 'Đã đồng bộ hồ sơ dự án.', ok ? 'ok' : 'err');
    showToast(status.message || 'Đồng bộ hoàn tất', ok ? 'ok' : 'err');
  } catch (err) {
    addLog(`Lỗi đồng bộ: ${err.message}`, 'err');
    showToast(`Lỗi đồng bộ: ${err.message}`, 'err');
  } finally {
    if (triggerBtn) triggerBtn.classList.remove('is-loading');
  }
}

el('btnSyncNow').addEventListener('click', () => triggerTeamSync(el('btnSyncNow')));
el('btnModalSyncNow').addEventListener('click', () => triggerTeamSync(el('btnModalSyncNow')));

el('btnSaveSyncConfig').addEventListener('click', async () => {
  const btn = el('btnSaveSyncConfig');
  btn.classList.add('is-loading');
  try {
    const res = await apiPost('/api/storage/config', {
      authorName: el('syncAuthorName').value.trim(),
      dataFilePath: el('syncDataFilePath').value.trim(),
      cloudMode: el('syncCloudMode').value,
      cloudUrl: el('syncCloudUrl').value.trim(),
      cloudToken: el('syncCloudToken').value.trim(),
      autoSync: el('syncAutoSync').checked,
      includePasswords: el('syncIncludePass').checked
    });
    if (res.syncConfig) populateSyncConfigForm(res.syncConfig);
    if (res.syncStatus) updateSyncStatusBadge(res.syncStatus);
    if (res.data) applySharedDataFromBackend(res.data, true);
    const ok = !(res.syncStatus && res.syncStatus.error);
    showToast(res.syncStatus?.message || 'Đã lưu cài đặt đồng bộ nhóm', ok ? 'ok' : 'err');
    addLog(`Đã cập nhật cài đặt đồng bộ nhóm → ${res.syncConfig?.dataFilePath || ''}`, ok ? 'ok' : 'err');
  } catch (err) {
    showToast(err.message, 'err');
  } finally {
    btn.classList.remove('is-loading');
  }
});

function getActiveProject() {
  return state.projects.find((p) => p.id === state.activeProjectId) || state.projects[0] || null;
}

function renderProjectSelect() {
  const select = el('projectSelect');
  select.innerHTML = '';
  for (const proj of state.projects) {
    const opt = document.createElement('option');
    opt.value = proj.id;
    const camCount = Array.isArray(proj.cameras) ? proj.cameras.length : 0;
    opt.textContent = camCount > 0 ? `${proj.name} (${camCount} cam)` : proj.name;
    opt.selected = proj.id === state.activeProjectId;
    select.appendChild(opt);
  }
  const active = getActiveProject();
  if (active) el('siteNameInput').value = active.name;
}

function captureFullProjectSettings() {
  return {
    ...captureCurrentPresetData(),
    globalUser: el('globalUser').value.trim() || 'admin',
    globalPort: Number(el('globalPort').value) || 80,
    srcO1: el('srcO1').value,
    srcO2: el('srcO2').value,
    srcO3: el('srcO3').value,
    srcFrom: el('srcFrom').value,
    srcTo: el('srcTo').value
  };
}

function applyProjectToWorkspace(proj, rememberActive = true) {
  if (!proj) return;
  state.activeProjectId = proj.id;
  el('siteNameInput').value = proj.name;
  if (rememberActive) {
    try { localStorage.setItem('mtc-active-project-id', proj.id); } catch (_) {}
  }
  if (proj.settings) {
    applyPresetData(proj.settings);
    if (proj.settings.globalUser) el('globalUser').value = proj.settings.globalUser;
    if (proj.settings.globalPort) el('globalPort').value = String(proj.settings.globalPort);
    if (proj.settings.srcO1 !== undefined) el('srcO1').value = String(proj.settings.srcO1);
    if (proj.settings.srcO2 !== undefined) el('srcO2').value = String(proj.settings.srcO2);
    if (proj.settings.srcO3 !== undefined) el('srcO3').value = String(proj.settings.srcO3);
    if (proj.settings.srcFrom !== undefined) el('srcFrom').value = String(proj.settings.srcFrom);
    if (proj.settings.srcTo !== undefined) el('srcTo').value = String(proj.settings.srcTo);
    updateConnSummary();
  }
  if (Array.isArray(proj.cameras)) {
    state.cameras = JSON.parse(JSON.stringify(proj.cameras));
    state.selectedIds = new Set(state.cameras.map((c) => c.id));
  }
  renderProjectSelect();
  renderTable();
}

function resetProjectForm() {
  state.editingProjectId = null;
  el('projectFormHeading').textContent = 'Thêm hồ sơ dự án mới';
  el('btnProjSubmit').textContent = 'Thêm hồ sơ mới';
  el('btnProjResetForm').classList.add('hidden');
  el('projName').value = '';
  el('projNote').value = '';
  el('projDstPrefix').value = getTargetPrefix3();
  el('projGateway').value = el('dstGateway').value.trim();
  el('projOsdPrefix').value = el('osdPrefix').value.trim();
  el('projUser').value = el('globalUser').value.trim() || 'admin';
  el('projPort').value = el('globalPort').value || '80';
  el('projIncludeCurrent').checked = true;
}

function renderProjectListInModal() {
  const wrap = el('projectListWrap');
  wrap.innerHTML = '';
  for (const proj of state.projects) {
    const isActive = proj.id === state.activeProjectId;
    const camCount = Array.isArray(proj.cameras) ? proj.cameras.length : 0;
    const dst = proj.settings && proj.settings.dstO1
      ? `${proj.settings.dstO1}.${proj.settings.dstO2}.${proj.settings.dstO3}.x`
      : 'Chưa cấu hình IP';
    const osd = proj.settings && proj.settings.osdPrefix ? `OSD: ${proj.settings.osdPrefix}` : '';
    const author = proj.updatedBy || proj.createdBy ? `Bởi: ${proj.updatedBy || proj.createdBy}` : '';
    const updated = proj.updatedAt ? new Date(proj.updatedAt).toLocaleString('vi-VN', { hour12: false }) : '';

    const item = document.createElement('div');
    item.className = `project-item ${isActive ? 'is-active' : ''}`;
    item.innerHTML = `<div class="project-item-info">
      <div class="project-item-title">
        <span>${escapeHtml(proj.name)}</span>
        ${isActive ? '<span class="pill pill-on">Đang mở</span>' : ''}
        <span class="pill pill-neutral">${camCount} cam</span>
      </div>
      <div class="project-item-meta">${escapeHtml([proj.note, dst, osd, author, updated].filter(Boolean).join(' · '))}</div>
    </div>
    <div class="project-item-actions">
      ${!isActive ? `<button type="button" class="btn btn-primary btn-sm" data-proj-switch="${escapeHtml(proj.id)}">Mở</button>` : ''}
      <button type="button" class="btn btn-soft btn-sm" data-proj-edit="${escapeHtml(proj.id)}">Sửa</button>
      ${state.projects.length > 1 ? `<button type="button" class="btn btn-danger btn-sm" data-proj-del="${escapeHtml(proj.id)}">Xóa</button>` : ''}
    </div>`;
    wrap.appendChild(item);
  }

  wrap.querySelectorAll('[data-proj-switch]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const target = state.projects.find((p) => p.id === btn.dataset.projSwitch);
      if (target) {
        applyProjectToWorkspace(target);
        renderProjectListInModal();
        showToast(`Đã chuyển sang dự án "${target.name}"`, 'ok');
        addLog(`Đã chuyển sang hồ sơ dự án "${target.name}" (${(target.cameras || []).length} camera).`, 'info');
      }
    });
  });

  wrap.querySelectorAll('[data-proj-edit]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const target = state.projects.find((p) => p.id === btn.dataset.projEdit);
      if (!target) return;
      state.editingProjectId = target.id;
      el('projectFormHeading').textContent = `Chỉnh sửa hồ sơ: ${target.name}`;
      el('btnProjSubmit').textContent = 'Cập nhật hồ sơ';
      el('btnProjResetForm').classList.remove('hidden');
      el('projName').value = target.name || '';
      el('projNote').value = target.note || '';
      const s = target.settings || {};
      el('projDstPrefix').value = s.dstO1 ? `${s.dstO1}.${s.dstO2}.${s.dstO3}` : getTargetPrefix3();
      el('projGateway').value = s.dstGateway || '';
      el('projOsdPrefix').value = s.osdPrefix || '';
      el('projUser').value = s.globalUser || 'admin';
      el('projPort').value = String(s.globalPort || 80);
      el('projIncludeCurrent').checked = target.id === state.activeProjectId;
      el('projName').focus();
    });
  });

  wrap.querySelectorAll('[data-proj-del]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const target = state.projects.find((p) => p.id === btn.dataset.projDel);
      if (!target || state.projects.length <= 1) return;
      if (!window.confirm(`Xóa hồ sơ dự án "${target.name}" khỏi danh sách dùng chung?`)) return;
      state.deletedProjects[target.id] = new Date().toISOString();
      state.projects = state.projects.filter((p) => p.id !== target.id);
      if (state.activeProjectId === target.id) {
        applyProjectToWorkspace(state.projects[0]);
      } else {
        renderProjectSelect();
      }
      if (state.editingProjectId === target.id) resetProjectForm();
      renderProjectListInModal();
      await persistSharedDataToBackend(true);
      showToast(`Đã xóa hồ sơ "${target.name}"`, 'info');
    });
  });
}

function openProjectModal(focusNew = true, tab = 'list') {
  setProjectModalTab(tab);
  if (focusNew) resetProjectForm();
  renderProjectListInModal();
  el('projectModal').classList.remove('hidden');
  if (focusNew && tab === 'list') el('projName').focus();
}

el('btnAddProject').addEventListener('click', () => openProjectModal(true, 'list'));
el('btnManageProjects').addEventListener('click', () => openProjectModal(false, 'list'));
el('btnProjResetForm').addEventListener('click', resetProjectForm);

el('projectSelect').addEventListener('change', () => {
  const target = state.projects.find((p) => p.id === el('projectSelect').value);
  if (target) {
    applyProjectToWorkspace(target);
    showToast(`Đã mở hồ sơ "${target.name}"`, 'ok');
    addLog(`Đã chuyển sang hồ sơ dự án "${target.name}".`, 'info');
  }
});

el('btnSaveProject').addEventListener('click', async () => {
  const active = getActiveProject();
  if (!active) return openProjectModal(true, 'list');
  const author = state.syncConfig.authorName || 'Kỹ thuật viên';
  active.settings = captureFullProjectSettings();
  active.cameras = JSON.parse(JSON.stringify(state.cameras));
  active.updatedBy = author;
  if (!active.createdBy) active.createdBy = author;
  active.updatedAt = new Date().toISOString();
  renderProjectSelect();
  await persistSharedDataToBackend(false);
  addLog(`Đã lưu cấu hình & ${state.cameras.length} camera vào hồ sơ "${active.name}".`, 'ok');
});

el('btnProjSubmit').addEventListener('click', async () => {
  const name = el('projName').value.trim();
  if (!name) {
    showToast('Vui lòng nhập tên dự án / công trình', 'err');
    el('projName').focus();
    return;
  }
  const note = el('projNote').value.trim();
  const prefixRaw = el('projDstPrefix').value.trim();
  const prefixParts = prefixRaw.split('.');
  const gw = el('projGateway').value.trim();
  const osdPrefix = el('projOsdPrefix').value.trim();
  const user = el('projUser').value.trim() || 'admin';
  const port = Number(el('projPort').value) || 80;
  const includeCurrent = el('projIncludeCurrent').checked;
  const author = state.syncConfig.authorName || 'Kỹ thuật viên';

  const baseSettings = includeCurrent ? captureFullProjectSettings() : {};
  if (prefixParts.length === 3 && prefixParts.every((p) => /^\d+$/.test(p) && Number(p) <= 255)) {
    baseSettings.dstO1 = prefixParts[0];
    baseSettings.dstO2 = prefixParts[1];
    baseSettings.dstO3 = prefixParts[2];
    baseSettings.dstStartIp = `${prefixRaw}.101`;
  }
  if (gw && isValidIp(gw)) baseSettings.dstGateway = gw;
  baseSettings.osdPrefix = osdPrefix;
  baseSettings.globalUser = user;
  baseSettings.globalPort = port;

  if (state.editingProjectId) {
    const existing = state.projects.find((p) => p.id === state.editingProjectId);
    if (existing) {
      existing.name = name;
      existing.note = note;
      existing.updatedBy = author;
      existing.settings = { ...(existing.settings || {}), ...baseSettings };
      if (includeCurrent) existing.cameras = JSON.parse(JSON.stringify(state.cameras));
      existing.updatedAt = new Date().toISOString();
      if (existing.id === state.activeProjectId) applyProjectToWorkspace(existing);
      else renderProjectSelect();
      await persistSharedDataToBackend(false);
    }
  } else {
    const newProj = {
      id: `proj-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
      name,
      note,
      createdBy: author,
      updatedBy: author,
      updatedAt: new Date().toISOString(),
      settings: baseSettings,
      cameras: includeCurrent ? JSON.parse(JSON.stringify(state.cameras)) : []
    };
    state.projects.unshift(newProj);
    applyProjectToWorkspace(newProj);
    await persistSharedDataToBackend(false);
    addLog(`Đã tạo hồ sơ dự án dùng chung "${name}".`, 'ok');
  }

  resetProjectForm();
  renderProjectListInModal();
});

el('btnExportProjects').addEventListener('click', () => {
  downloadBlob(
    JSON.stringify({ tool: 'MyToolCamera-Projects', exportedAt: new Date().toISOString(), projects: state.projects }, null, 2),
    'application/json',
    `MyToolCamera-HoSoDuAn-${fileStamp()}.json`
  );
  showToast(`Đã xuất ${state.projects.length} hồ sơ dự án (JSON)`, 'ok');
});

el('btnImportProjects').addEventListener('click', () => el('projectsFileInput').click());
el('projectsFileInput').addEventListener('change', async (e) => {
  const file = e.target.files?.[0];
  e.target.value = '';
  if (!file) return;
  try {
    const parsed = JSON.parse(await file.text());
    const incoming = Array.isArray(parsed.projects) ? parsed.projects : (Array.isArray(parsed) ? parsed : null);
    if (!incoming || !incoming.length) throw new Error('Tệp JSON không chứa danh sách hồ sơ hợp lệ');
    let added = 0;
    for (const p of incoming) {
      if (!p || !p.name) continue;
      const id = p.id && !state.projects.some((x) => x.id === p.id) ? p.id : `proj-${Date.now()}-${added}`;
      state.projects.push({ ...p, id, updatedAt: p.updatedAt || new Date().toISOString() });
      added++;
    }
    renderProjectSelect();
    renderProjectListInModal();
    await persistSharedDataToBackend(true);
    showToast(`Đã nhập & lưu ${added} hồ sơ dự án`, 'ok');
  } catch (err) {
    showToast(`Lỗi nhập hồ sơ: ${err.message}`, 'err');
  }
});

// Global password visibility toggle
el('btnToggleGlobalPass').addEventListener('click', () => {
  const inp = el('globalPass');
  inp.type = inp.type === 'password' ? 'text' : 'password';
});

function updateConnSummary() {
  const user = el('globalUser').value.trim() || 'admin';
  const port = el('globalPort').value.trim() || '80';
  const net = `${el('srcO1').value}.${el('srcO2').value}.${el('srcO3').value}.${el('srcFrom').value}-${el('srcTo').value}`;
  el('connSummaryPill').textContent = `${user} · ${net} · Port ${port}`;
}

['globalUser', 'globalPort', 'srcO1', 'srcO2', 'srcO3', 'srcFrom', 'srcTo'].forEach((id) => {
  el(id).addEventListener('input', updateConnSummary);
});

// =========================================================================
// Presets / Profiles (Built-in + Custom in localStorage)
// =========================================================================
const DEFAULT_PRESETS = {
  'builtin-factory': {
    label: 'Mẫu chuẩn: Nhà xưởng (25fps · 2048K · VBR)',
    builtin: true,
    data: { mainFps: 25, mainBitrate: 2048, mainIframe: 50, bitrateType: 'VBR', subFps: 15, subBitrate: 768, subIframe: 30, subCodec: 'keep', changeIframe: true, disableDynAnalysis: true, disableMotionEvent: false, gmtOffset: 7 }
  },
  'builtin-office': {
    label: 'Mẫu chuẩn: Văn phòng (15fps · 1024K · VBR)',
    builtin: true,
    data: { mainFps: 15, mainBitrate: 1024, mainIframe: 30, bitrateType: 'VBR', subFps: 12, subBitrate: 512, subIframe: 24, subCodec: 'H.264', changeIframe: true, disableDynAnalysis: true, disableMotionEvent: false, gmtOffset: 7 }
  },
  'builtin-eco': {
    label: 'Mẫu chuẩn: Tiết kiệm lưu trữ (12fps · 768K · H.265)',
    builtin: true,
    data: { mainFps: 12, mainBitrate: 768, mainIframe: 24, bitrateType: 'VBR', subFps: 10, subBitrate: 384, subIframe: 20, subCodec: 'H.265', changeIframe: true, disableDynAnalysis: true, disableMotionEvent: true, gmtOffset: 7 }
  }
};

function getCustomPresets() {
  return state.customPresets || {};
}

function saveCustomPresets(map) {
  state.customPresets = map || {};
  persistSharedDataToBackend(true);
}

function renderPresetSelect() {
  const select = el('presetSelect');
  const prev = select.value;
  const all = { ...DEFAULT_PRESETS, ...getCustomPresets() };
  select.innerHTML = '';
  for (const [key, item] of Object.entries(all)) {
    const opt = document.createElement('option');
    opt.value = key;
    opt.textContent = item.label || key;
    select.appendChild(opt);
  }
  if (prev && all[prev]) select.value = prev;
}

function captureCurrentPresetData() {
  return {
    dstO1: el('dstO1').value,
    dstO2: el('dstO2').value,
    dstO3: el('dstO3').value,
    dstStartIp: el('dstStartIp').value,
    dstMask: el('dstMask').value,
    dstGateway: el('dstGateway').value,
    dstDns1: el('dstDns1').value,
    dstDns2: el('dstDns2').value,
    ipMode: state.ipMode,
    gmtOffset: parseGmtOffset(),
    mainFps: Number(el('mainFps').value),
    mainBitrate: Number(el('mainBitrate').value),
    mainIframe: Number(el('mainIframe').value),
    bitrateType: el('bitrateType').value,
    subFps: Number(el('subFps').value),
    subBitrate: Number(el('subBitrate').value),
    subIframe: Number(el('subIframe').value),
    subCodec: el('subCodec').value,
    changeIframe: el('changeIframe').checked,
    disableDynAnalysis: el('disableDynAnalysis').checked,
    disableMotionEvent: el('disableMotionEvent').checked,
    osdPrefix: el('osdPrefix').value,
    osdSep: el('osdSep').value
  };
}

function applyPresetData(d) {
  if (!d) return;
  const setVal = (id, v) => { if (v !== undefined && v !== null) el(id).value = String(v); };
  setVal('dstO1', d.dstO1);
  setVal('dstO2', d.dstO2);
  setVal('dstO3', d.dstO3);
  setVal('dstStartIp', d.dstStartIp);
  setVal('dstMask', d.dstMask);
  setVal('dstGateway', d.dstGateway);
  setVal('dstDns1', d.dstDns1);
  setVal('dstDns2', d.dstDns2);
  if (d.ipMode) setIpMode(d.ipMode);
  setVal('gmtOffset', d.gmtOffset);
  setVal('mainFps', d.mainFps);
  setVal('mainBitrate', d.mainBitrate);
  setVal('mainIframe', d.mainIframe);
  setVal('bitrateType', d.bitrateType);
  setVal('subFps', d.subFps);
  setVal('subBitrate', d.subBitrate);
  setVal('subIframe', d.subIframe);
  setVal('subCodec', d.subCodec);
  if (typeof d.changeIframe === 'boolean') el('changeIframe').checked = d.changeIframe;
  if (typeof d.disableDynAnalysis === 'boolean') el('disableDynAnalysis').checked = d.disableDynAnalysis;
  if (typeof d.disableMotionEvent === 'boolean') el('disableMotionEvent').checked = d.disableMotionEvent;
  setVal('osdPrefix', d.osdPrefix);
  setVal('osdSep', d.osdSep);
  updateClock();
  renderTable();
}

el('btnLoadPreset').addEventListener('click', () => {
  const key = el('presetSelect').value;
  const all = { ...DEFAULT_PRESETS, ...getCustomPresets() };
  if (!all[key]) return;
  applyPresetData(all[key].data);
  showToast(`Đã áp dụng: ${all[key].label}`, 'ok');
  addLog(`Đã áp dụng hồ sơ mẫu "${all[key].label}".`, 'info');
});

el('btnSavePreset').addEventListener('click', () => {
  const defaultName = el('siteNameInput').value.trim() || 'Mẫu công trình mới';
  const name = window.prompt('Nhập tên hồ sơ cấu hình mẫu:', defaultName);
  if (!name || !name.trim()) return;
  const custom = getCustomPresets();
  const key = `custom-${Date.now()}`;
  custom[key] = { label: `Tự lưu: ${name.trim()}`, builtin: false, data: captureCurrentPresetData() };
  saveCustomPresets(custom);
  renderPresetSelect();
  el('presetSelect').value = key;
  showToast(`Đã lưu mẫu "${name.trim()}"`, 'ok');
});

el('btnDeletePreset').addEventListener('click', () => {
  const key = el('presetSelect').value;
  if (!key || DEFAULT_PRESETS[key]) {
    showToast('Không thể xóa mẫu mặc định của hệ thống', 'info');
    return;
  }
  const custom = getCustomPresets();
  delete custom[key];
  saveCustomPresets(custom);
  renderPresetSelect();
  showToast('Đã xóa hồ sơ mẫu', 'info');
});

document.querySelectorAll('[data-vpreset]').forEach((btn) => {
  btn.addEventListener('click', () => {
    const key = `builtin-${btn.dataset.vpreset}`;
    if (DEFAULT_PRESETS[key]) {
      applyPresetData(DEFAULT_PRESETS[key].data);
      showToast(`Đã áp dụng ${btn.textContent}`, 'ok');
    }
  });
});

// =========================================================================
// Project Audit History (localStorage)
// =========================================================================
function getHistory() {
  return state.history || [];
}

function recordHistory(action, okCount, failCount, detail = '') {
  const list = getHistory();
  list.unshift({
    time: new Date().toISOString(),
    site: el('siteNameInput').value.trim() || 'Công trình chung',
    action,
    ok: okCount,
    fail: failCount,
    detail,
    actor: state.syncConfig.authorName || ''
  });
  state.history = list.slice(0, 100);
  renderHistory();
  persistSharedDataToBackend(true);
}

function renderHistory() {
  const container = el('historyList');
  if (!container) return;
  const list = getHistory();
  if (!list.length) {
    container.innerHTML = '<span class="hint">Chưa có lịch sử thao tác nào.</span>';
    return;
  }
  container.innerHTML = '';
  for (const h of list) {
    const row = document.createElement('div');
    row.className = 'history-item';
    const ts = new Date(h.time).toLocaleString('vi-VN', { hour12: false });
    const badgeClass = h.fail > 0 ? (h.ok > 0 ? 'pill-warn' : 'pill-err') : 'pill-ok';
    row.innerHTML = `<div class="history-item-main">
      <span class="history-time">${escapeHtml(ts)}</span>
      <strong>${escapeHtml(h.site)}</strong>
      <span>· ${escapeHtml(h.action)}</span>
      ${h.actor ? `<span class="hint">· ${escapeHtml(h.actor)}</span>` : ''}
      ${h.detail ? `<span class="hint">(${escapeHtml(h.detail)})</span>` : ''}
    </div>
    <span class="pill ${badgeClass}">${h.ok} OK${h.fail > 0 ? ` · ${h.fail} lỗi` : ''}</span>`;
    container.appendChild(row);
  }
}

el('btnClearHistory').addEventListener('click', async () => {
  state.history = [];
  renderHistory();
  await persistSharedDataToBackend(true);
  showToast('Đã xóa lịch sử công trình', 'info');
});

el('btnExportHistory').addEventListener('click', () => {
  const list = getHistory();
  if (!list.length) return showToast('Chưa có lịch sử để xuất', 'info');
  downloadBlob(
    JSON.stringify({ exportedAt: new Date().toISOString(), history: list }, null, 2),
    'application/json',
    `MyToolCamera-History-${fileStamp()}.json`
  );
  showToast('Đã xuất lịch sử công trình (JSON)', 'ok');
});

// =========================================================================
// Helpers & Network API
// =========================================================================
function fileStamp() {
  return new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-');
}

function downloadBlob(content, mime, filename) {
  const blob = new Blob([content], { type: mime });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

function parseGmtOffset() {
  const raw = el('gmtOffset').value;
  if (raw === '' || raw === null || raw === undefined) return 7;
  const parsed = Number(raw);
  return Number.isFinite(parsed) ? Math.max(-12, Math.min(14, Math.trunc(parsed))) : 7;
}

function formatGmtLabel(gmt) {
  return `GMT${gmt >= 0 ? '+' : ''}${gmt}`;
}

function replaceUrlHost(urlStr, newHost) {
  if (!urlStr || !newHost) return urlStr;
  try {
    const parsed = new URL(urlStr);
    if (parsed.hostname === '127.0.0.1' || parsed.hostname === 'localhost') return urlStr;
    parsed.hostname = newHost;
    return parsed.toString();
  } catch (_) {
    return urlStr;
  }
}

function isValidIp(ip) {
  if (typeof ip !== 'string') return false;
  const parts = ip.trim().split('.');
  if (parts.length !== 4) return false;
  return parts.every((p) => /^\d+$/.test(p) && Number(p) >= 0 && Number(p) <= 255);
}

function ipToInt(ip) {
  const p = ip.split('.').map(Number);
  return ((p[0] << 24) >>> 0) + (p[1] << 16) + (p[2] << 8) + p[3];
}

function intToIp(n) {
  return [(n >>> 24) & 255, (n >>> 16) & 255, (n >>> 8) & 255, n & 255].join('.');
}

async function apiPost(url, payload) {
  const res = await fetch(url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload)
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `Lỗi máy chủ (HTTP ${res.status})`);
  }
  return data;
}

async function runBusyTask(triggerBtn, taskFn) {
  if (state.busy || state.scanning) return;
  state.busy = true;
  if (triggerBtn) triggerBtn.classList.add('is-loading');
  updateButtons();
  try {
    await taskFn();
  } catch (err) {
    const msg = err.message || 'Không thể kết nối máy chủ';
    addLog(`Lỗi: ${msg}`, 'err');
    showToast(msg, 'err');
  } finally {
    state.busy = false;
    if (triggerBtn) triggerBtn.classList.remove('is-loading');
    updateButtons();
  }
}

// =========================================================================
// Tabs & IP Mode Toggle
// =========================================================================
document.querySelectorAll('.tab-btn').forEach((btn) => {
  btn.addEventListener('click', () => {
    document.querySelectorAll('.tab-btn').forEach((b) => {
      b.classList.remove('active');
      b.setAttribute('aria-selected', 'false');
    });
    document.querySelectorAll('.tab-panel').forEach((p) => p.classList.remove('active'));
    btn.classList.add('active');
    btn.setAttribute('aria-selected', 'true');
    el(btn.dataset.tab).classList.add('active');
    state.activeTab = btn.dataset.tab;
    renderTable();
  });
});

function setIpMode(mode) {
  state.ipMode = mode === 'sequential' ? 'sequential' : 'preserve_octet';
  el('modePreserveBtn').classList.toggle('active', state.ipMode === 'preserve_octet');
  el('modeSequentialBtn').classList.toggle('active', state.ipMode === 'sequential');
  el('dstPrefixGroup').classList.toggle('hidden', state.ipMode === 'sequential');
  el('dstStartIpGroup').classList.toggle('hidden', state.ipMode !== 'sequential');
  renderTable();
}

el('modePreserveBtn').addEventListener('click', () => setIpMode('preserve_octet'));
el('modeSequentialBtn').addEventListener('click', () => setIpMode('sequential'));
el('dstStartIp').addEventListener('input', () => {
  const v = el('dstStartIp').value.trim();
  if (isValidIp(v)) {
    const p = v.split('.');
    el('dstGateway').value = `${p[0]}.${p[1]}.${p[2]}.1`;
  }
  renderTable();
});

el('btnClearCustomIps').addEventListener('click', () => {
  state.cameras.forEach((c) => { c.customNewIp = ''; });
  renderTable();
  showToast('Đã xóa các IP tùy chỉnh từ CSV', 'info');
});

// Live target timezone clock
function updateClock() {
  const gmt = parseGmtOffset();
  const target = new Date(Date.now() + gmt * 3600000);
  const pad = (n) => String(n).padStart(2, '0');
  const datePart = `${pad(target.getUTCDate())}/${pad(target.getUTCMonth() + 1)}/${target.getUTCFullYear()}`;
  const timePart = `${pad(target.getUTCHours())}:${pad(target.getUTCMinutes())}:${pad(target.getUTCSeconds())}`;
  el('pcClockText').textContent = `${datePart} ${timePart} (${formatGmtLabel(gmt)})`;
}
setInterval(updateClock, 1000);
el('gmtOffset').addEventListener('input', updateClock);
updateClock();

// Show password toggle for Tab 2
el('showPassCheck').addEventListener('change', (e) => {
  const t = e.target.checked ? 'text' : 'password';
  el('newPass1').type = t;
  el('newPass2').type = t;
  el('activatePass').type = t;
});

// ONVIF user fields toggle
el('onvifCreateUser').addEventListener('change', (e) => {
  el('onvifUserFields').classList.toggle('hidden', !e.target.checked);
});

function getGlobalAuth() {
  return {
    username: el('globalUser').value.trim(),
    password: el('globalPass').value
  };
}

function getTargetPrefix3() {
  return `${el('dstO1').value.trim()}.${el('dstO2').value.trim()}.${el('dstO3').value.trim()}`;
}

function computePreviewMap() {
  const map = new Map();
  const isDhcp = el('dstDhcp').checked;
  const startIpStr = el('dstStartIp').value.trim();
  const startInt = isValidIp(startIpStr) ? ipToInt(startIpStr) : 0;
  let seqIdx = 0;

  for (const cam of state.cameras) {
    if (isDhcp) {
      map.set(cam.id, 'DHCP');
      continue;
    }
    if (cam.customNewIp && cam.customNewIp.trim()) {
      map.set(cam.id, cam.customNewIp.trim());
      continue;
    }
    if (state.ipMode === 'sequential') {
      if (state.selectedIds.has(cam.id) && startInt > 0) {
        map.set(cam.id, intToIp((startInt + seqIdx) >>> 0));
        seqIdx++;
      } else {
        map.set(cam.id, '-');
      }
    } else {
      const srcIp = cam.displayIp || cam.ip;
      const lastOctet = (srcIp && srcIp.split('.')[3]) || '1';
      map.set(cam.id, `${getTargetPrefix3()}.${lastOctet}`);
    }
  }
  return map;
}

function buildLocalRtspPreview(cam) {
  if (cam.rtspMain) return { main: cam.rtspMain, sub: cam.rtspSub || '' };
  const brand = (cam.protocolOverride && cam.protocolOverride !== 'auto')
    ? cam.protocolOverride
    : (cam.detectedProtocol || 'onvif');
  const host = cam.displayIp || cam.ip;
  const rtspPort = (cam.openPorts && !cam.openPorts.includes(554) && cam.openPorts.includes(8554)) ? 8554 : 554;
  const u = cam.username || el('globalUser').value.trim();
  const p = cam.password || el('globalPass').value;
  const creds = u ? `${encodeURIComponent(u)}:${encodeURIComponent(p)}@` : '';
  const base = `rtsp://${creds}${host}:${rtspPort}`;
  if (brand === 'hikvision') return { main: `${base}/Streaming/Channels/101`, sub: `${base}/Streaming/Channels/102` };
  if (brand === 'dahua') return { main: `${base}/cam/realmonitor?channel=1&subtype=0`, sub: `${base}/cam/realmonitor?channel=1&subtype=1` };
  if (brand === 'uniview') return { main: `${base}/unicast/c1/s0/live`, sub: `${base}/unicast/c1/s1/live` };
  return { main: `${base}/stream1`, sub: `${base}/stream2` };
}

function recalcOsdNames() {
  const prefix = el('osdPrefix').value.trim();
  const sep = el('osdSep').value;
  state.cameras.forEach((cam, idx) => {
    const base = cam.osdName || cam.name || `Cam ${idx + 1}`;
    cam.newOsdName = prefix ? `${prefix}${sep}${base}` : base;
  });
}

function getSelectedCameras() {
  return state.cameras.filter((c) => state.selectedIds.has(c.id));
}

function getFilteredCameras() {
  const q = state.searchQuery.trim().toLowerCase();
  const filter = state.brandFilter;
  return state.cameras.filter((cam) => {
    if (filter === 'hikvision') {
      const b = `${cam.detectedProtocol || ''} ${cam.brand || ''} ${cam.manufacturer || ''}`.toLowerCase();
      if (!b.includes('hikvision') && !b.includes('ezviz') && !b.includes('hilook')) return false;
    } else if (filter === 'dahua') {
      const b = `${cam.detectedProtocol || ''} ${cam.brand || ''} ${cam.manufacturer || ''}`.toLowerCase();
      if (!b.includes('dahua') && !b.includes('kbvision') && !b.includes('imou') && !b.includes('amcrest')) return false;
    } else if (filter === 'onvif') {
      const b = `${cam.detectedProtocol || ''} ${cam.brand || ''}`.toLowerCase();
      if (b.includes('hikvision') || b.includes('dahua') || b.includes('kbvision')) return false;
    } else if (filter === 'unactivated') {
      if (cam.activated !== false) return false;
    } else if (filter === 'errors') {
      if (!cam.lastResult || cam.lastResult.success) return false;
    }

    if (!q) return true;
    const hay = [
      cam.ip, cam.displayIp, cam.mac, cam.model, cam.brand,
      cam.manufacturer, cam.serialNumber, cam.name, cam.osdName, cam.newOsdName
    ].filter(Boolean).join(' ').toLowerCase();
    return hay.includes(q);
  });
}

function getCameraType(cam) {
  if (['fixed', 'ptz', 'dual'].includes(cam.cameraType)) return cam.cameraType;
  return 'unknown';
}

function getTrackingStatusHtml(cam) {
  const type = getCameraType(cam);
  if (type === 'fixed') return '<span class="pill pill-neutral">Không áp dụng · mắt cố định</span>';

  const status = cam.trackingState || (cam.trackingEnabled === true ? 'enabled' : cam.trackingEnabled === false ? 'disabled' : 'unknown');
  let badge;
  if (status === 'enabled') badge = '<span class="pill pill-on">Đang bật</span>';
  else if (status === 'disabled') badge = '<span class="pill pill-off">Đang tắt</span>';
  else if (status === 'unsupported') badge = `<span class="pill pill-warn" title="${escapeHtml(cam.trackingReason || '')}">PTZ · API không hỗ trợ</span>`;
  else badge = `<span class="pill pill-warn" title="${escapeHtml(cam.trackingReason || '')}">Chưa đọc được</span>`;

  if (type === 'dual') {
    return `<div class="tracking-status"><span class="pill pill-neutral">Mắt cố định · không áp dụng</span>${badge}<small>Mắt PTZ · ${escapeHtml(cam.trackingReason || (status === 'enabled' ? 'Đang bật' : status === 'disabled' ? 'Đang tắt' : 'chưa xác định'))}</small></div>`;
  }
  return `<div class="tracking-status">${badge}${cam.trackingReason ? `<small>${escapeHtml(cam.trackingReason)}</small>` : ''}</div>`;
}

function getMotionStatusHtml(cam) {
  const status = cam.motionState || (cam.motionEnabled === true ? 'enabled' : cam.motionEnabled === false ? 'disabled' : 'unknown');
  if (status === 'enabled') return '<span class="pill pill-on">Đang bật</span>';
  if (status === 'disabled') return '<span class="pill pill-off">Đang tắt</span>';
  if (status === 'unsupported') return `<span class="pill pill-warn" title="${escapeHtml(cam.motionReason || '')}">API không hỗ trợ</span>`;
  return `<span class="pill pill-neutral" title="${escapeHtml(cam.motionReason || '')}">Chưa đọc</span>`;
}

function cameraColumns() {
  const selection = { key: 'select', label: '', className: 'selection-col' };
  const cols = {
    'tab-ip': [selection, { key: 'ip', label: 'IP hiện tại' }, { key: 'newIp', label: 'IP mới' }, { key: 'gateway', label: 'Gateway' }, { key: 'model', label: 'Model / Hãng' }, { key: 'serial', label: 'Serial / MAC' }, { key: 'status', label: 'Trạng thái' }],
    'tab-password': [selection, { key: 'ip', label: 'IP' }, { key: 'model', label: 'Model / Hãng' }, { key: 'activated', label: 'Kích hoạt' }, { key: 'serial', label: 'Serial / MAC' }, { key: 'status', label: 'Trạng thái' }],
    'tab-time': [selection, { key: 'ip', label: 'IP' }, { key: 'model', label: 'Model / Hãng' }, { key: 'serial', label: 'Serial / MAC' }, { key: 'status', label: 'Trạng thái đồng bộ giờ' }],
    'tab-video': [selection, { key: 'ip', label: 'IP' }, { key: 'model', label: 'Model / Hãng' }, { key: 'serial', label: 'Serial / MAC' }, { key: 'status', label: 'Trạng thái cấu hình video' }],
    'tab-osd': [selection, { key: 'ip', label: 'IP' }, { key: 'model', label: 'Model / Hãng' }, { key: 'osd', label: 'Tên OSD hiện tại' }, { key: 'newOsd', label: 'Tên OSD mới · có thể sửa' }, { key: 'status', label: 'Trạng thái OSD' }],
    'tab-tracking': [selection, { key: 'ip', label: 'IP' }, { key: 'model', label: 'Model / Hãng' }, { key: 'cameraType', label: 'Loại camera' }, { key: 'trackingChannel', label: 'Kênh PTZ' }, { key: 'tracking', label: 'Trạng thái tracking' }, { key: 'status', label: 'Trạng thái thao tác' }],
    'tab-motion': [selection, { key: 'ip', label: 'IP' }, { key: 'model', label: 'Model / Hãng' }, { key: 'motion', label: 'Motion Detection' }, { key: 'dynamicAnalysis', label: 'Dynamic Analysis' }, { key: 'motionSens', label: 'Độ nhạy' }, { key: 'status', label: 'Trạng thái thao tác' }],
    'tab-rtsp': [selection, { key: 'ip', label: 'IP' }, { key: 'model', label: 'Model / Hãng' }, { key: 'rtspMain', label: 'Link RTSP Main' }, { key: 'rtspSub', label: 'Link RTSP Sub' }, { key: 'status', label: 'Trạng thái RTSP / ONVIF' }],
    'tab-system': [selection, { key: 'ip', label: 'IP' }, { key: 'model', label: 'Model / Hãng' }, { key: 'online', label: 'Kết nối (Ping)' }, { key: 'serial', label: 'Serial / MAC' }, { key: 'status', label: 'Trạng thái hệ thống' }]
  };
  return cols[state.activeTab] || cols['tab-ip'];
}

function updateKpiStats() {
  const total = state.cameras.length;
  const selected = getSelectedCameras().length;
  let okCount = 0;
  let errCount = 0;
  for (const cam of state.cameras) {
    if (cam.lastResult) {
      if (cam.lastResult.success) okCount++;
      else errCount++;
    }
  }
  el('kpiTotal').textContent = String(total);
  el('kpiSelected').textContent = String(selected);
  el('kpiSuccess').textContent = String(okCount);
  el('kpiError').textContent = String(errCount);
}

function updateButtons() {
  const selCount = getSelectedCameras().length;
  const total = state.cameras.length;
  const visible = getFilteredCameras();
  const visibleSelCount = visible.filter((c) => state.selectedIds.has(c.id)).length;

  el('selectedInfo').textContent = `Đã chọn: ${selCount} / ${total}`;
  const canAct = selCount > 0 && !state.scanning && !state.busy;

  [
    'btnApplyIp', 'btnChangeGateway', 'btnApplyPass', 'btnActivateCams',
    'btnSyncTime', 'btnApplyVideo', 'btnApplyOsd', 'btnRefreshTracking',
    'btnTabTrackOn', 'btnTabTrackOff', 'btnRefreshMotion', 'btnMotionOn',
    'btnMotionOff', 'btnTestRtsp', 'btnCopyAllRtsp',
    'btnOnvifEnable', 'btnOnvifDisable', 'btnBatchPing', 'btnBatchReboot',
    'btnBackupConfig'
  ].forEach((id) => {
    const node = el(id);
    if (node) node.disabled = !canAct;
  });

  const hasCustomIps = state.cameras.some((c) => c.customNewIp);
  el('btnClearCustomIps').classList.toggle('hidden', !hasCustomIps);

  el('btnScan').disabled = state.scanning || state.busy;
  el('btnScan').classList.toggle('is-loading', state.scanning);
  el('btnStop').disabled = !state.scanning;
  el('btnExportCsv').disabled = total === 0;
  el('btnExportXlsx').disabled = total === 0 || state.busy;
  if (el('btnExportXlsxTab')) el('btnExportXlsxTab').disabled = total === 0 || state.busy;
  el('checkAll').checked = visible.length > 0 && visibleSelCount === visible.length;
  el('progressFill').classList.toggle('is-active', state.scanning);

  updateKpiStats();
}

function renderTable() {
  const tbody = el('cameraTbody');
  const columns = cameraColumns();
  const head = el('cameraHead');
  head.innerHTML = '';
  columns.forEach((column) => {
    const th = document.createElement('th');
    th.textContent = column.label;
    if (column.className) th.className = column.className;
    head.appendChild(th);
  });

  const visibleCams = getFilteredCameras();
  if (state.cameras.length === 0) {
    tbody.innerHTML = `<tr><td colspan="${columns.length}" class="empty-row">Nhấn <strong>Quét camera</strong> hoặc <strong>+ Thêm IP</strong> để bắt đầu.</td></tr>`;
    updateButtons();
    return;
  }
  if (visibleCams.length === 0) {
    tbody.innerHTML = `<tr><td colspan="${columns.length}" class="empty-row">Không có camera nào khớp với bộ lọc hiện tại.</td></tr>`;
    updateButtons();
    return;
  }

  const previewMap = state.activeTab === 'tab-ip' ? computePreviewMap() : new Map();
  const targetCounts = new Map();
  if (state.activeTab === 'tab-ip' && !el('dstDhcp').checked) {
    for (const cam of state.cameras) {
      if (!state.selectedIds.has(cam.id)) continue;
      const ip = previewMap.get(cam.id);
      if (ip && ip !== '-' && ip !== 'DHCP') {
        targetCounts.set(ip, (targetCounts.get(ip) || 0) + 1);
      }
    }
  }

  tbody.innerHTML = '';

  for (const cam of visibleCams) {
    const tr = document.createElement('tr');
    const isSelected = state.selectedIds.has(cam.id);
    if (isSelected) tr.classList.add('is-selected');

    const hasCustomAuth = Boolean(cam.username || cam.password || (cam.protocolOverride && cam.protocolOverride !== 'auto') || cam.customNewIp);
    const rtsp = (state.activeTab === 'tab-rtsp') ? buildLocalRtspPreview(cam) : null;

    columns.forEach((column) => {
      const td = document.createElement('td');
      const currentIp = cam.displayIp ? `${cam.displayIp} (${cam.ip}:${cam.port})` : cam.ip;
      const webPort = cam.httpPort || cam.port || 80;
      const webUrl = `http://${cam.ip}${webPort !== 80 ? `:${webPort}` : ''}/`;
      const previewGw = el('dstDhcp').checked ? 'Auto' : el('dstGateway').value.trim();
      const status = cam.lastResult
        ? `<span class="pill ${cam.lastResult.success ? 'pill-ok' : 'pill-err'}" title="${escapeHtml(cam.lastResult.message || '')}">${escapeHtml(cam.lastResult.message || '-')}</span>`
        : `<span class="hint">${escapeHtml(cam.discoverySource || 'Sẵn sàng')}</span>`;

      switch (column.key) {
        case 'select':
          td.className = 'selection-col';
          td.innerHTML = `<input type="checkbox" class="row-check" data-id="${escapeHtml(cam.id)}" ${isSelected ? 'checked' : ''} />`;
          break;
        case 'ip':
          td.innerHTML = `<div class="ip-cell">
            <a class="ip-link mono" href="${escapeHtml(webUrl)}" target="_blank" rel="noopener noreferrer" title="Mở web camera (${escapeHtml(webUrl)})">${escapeHtml(currentIp)}</a>
            <button type="button" class="row-action-btn copy-btn" data-copy="${escapeHtml(cam.displayIp || cam.ip)}" title="Sao chép IP">
              <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2"><rect x="9" y="9" width="13" height="13" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>
            </button>
            <button type="button" class="row-action-btn snap-btn" data-id="${escapeHtml(cam.id)}" title="Xem ảnh chụp nhanh (Snapshot) & đặt tên OSD">
              <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2"><path d="M14.5 4h-5L7 7H4a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2V9a2 2 0 0 0-2-2h-3l-2.5-3z"/><circle cx="12" cy="13" r="3"/></svg>
            </button>
            <button type="button" class="row-action-btn auth-btn ${hasCustomAuth ? 'has-custom' : ''}" data-id="${escapeHtml(cam.id)}" title="${hasCustomAuth ? 'Đang dùng cấu hình riêng (bấm để sửa)' : 'Đặt mật khẩu / cổng / IP riêng cho camera này'}">
              <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2"><circle cx="7.5" cy="15.5" r="5.5"/><path d="m21 2-9.6 9.6M15.5 7.5l3 3L22 7l-3-3"/></svg>
            </button>
          </div>`;
          break;
        case 'newIp': {
          const preview = previewMap.get(cam.id) || '-';
          const hasConflict = isSelected && (targetCounts.get(preview) || 0) > 1;
          const customMark = cam.customNewIp ? ' ★' : '';
          td.innerHTML = hasConflict
            ? `<span class="ip-conflict mono" title="Trùng IP đích với camera khác đã chọn">${escapeHtml(preview)} (Trùng)</span>`
            : `<span class="ip-preview mono" title="${cam.customNewIp ? 'IP tùy chỉnh (từ CSV hoặc nhập riêng)' : ''}">${escapeHtml(preview + customMark)}</span>`;
          break;
        }
        case 'gateway':
          td.className = 'mono';
          td.textContent = cam.gateway || previewGw || '-';
          break;
        case 'model':
          td.textContent = cam.model || cam.brand || '-';
          break;
        case 'activated':
          td.innerHTML = cam.activated === false
            ? '<span class="pill pill-warn">Chưa kích hoạt</span>'
            : '<span class="pill pill-ok">Đã kích hoạt</span>';
          break;
        case 'serial':
          td.className = 'mono';
          td.textContent = cam.serialNumber || cam.mac || '-';
          break;
        case 'osd':
          td.textContent = cam.osdName || cam.name || '-';
          break;
        case 'newOsd':
          td.innerHTML = `<input type="text" class="osd-edit" data-id="${escapeHtml(cam.id)}" value="${escapeHtml(cam.newOsdName || cam.osdName || cam.name || '')}" />`;
          break;
        case 'cameraType': {
          const typeSelect = document.createElement('select');
          typeSelect.className = 'input camera-type-select';
          typeSelect.dataset.id = cam.id;
          [['unknown', 'Chưa xác định'], ['fixed', 'Camera cố định'], ['ptz', 'Camera PTZ'], ['dual', 'Hai mắt (cố định + PTZ)']].forEach(([value, label]) => {
            const option = document.createElement('option');
            option.value = value;
            option.textContent = label;
            option.selected = getCameraType(cam) === value;
            typeSelect.appendChild(option);
          });
          td.appendChild(typeSelect);
          break;
        }
        case 'trackingChannel': {
          const channelInput = document.createElement('input');
          channelInput.type = 'number';
          channelInput.min = '1';
          channelInput.max = '255';
          channelInput.step = '1';
          channelInput.value = String(cam.trackingChannel || 1);
          channelInput.className = 'input tracking-channel-input mono';
          channelInput.dataset.id = cam.id;
          channelInput.title = 'Kênh API PTZ (1–255)';
          td.appendChild(channelInput);
          break;
        }
        case 'tracking': td.innerHTML = getTrackingStatusHtml(cam); break;
        case 'motion': td.innerHTML = getMotionStatusHtml(cam); break;
        case 'dynamicAnalysis':
          if (cam.dynamicAnalysis === true) td.innerHTML = '<span class="pill pill-on">Đang bật</span>';
          else if (cam.dynamicAnalysis === false) td.innerHTML = '<span class="pill pill-off">Đang tắt</span>';
          else td.innerHTML = '<span class="hint">-</span>';
          break;
        case 'motionSens':
          td.className = 'mono';
          td.textContent = typeof cam.motionSensitivity === 'number' ? String(cam.motionSensitivity) : '-';
          break;
        case 'rtspMain':
          td.innerHTML = `<div class="rtsp-cell">
            <span class="rtsp-text mono" title="${escapeHtml(rtsp.main)}">${escapeHtml(rtsp.main)}</span>
            <button type="button" class="row-action-btn copy-btn" data-copy="${escapeHtml(rtsp.main)}" title="Sao chép RTSP Main">
              <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2"><rect x="9" y="9" width="13" height="13" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>
            </button>
          </div>`;
          break;
        case 'rtspSub':
          td.innerHTML = `<div class="rtsp-cell">
            <span class="rtsp-text mono" title="${escapeHtml(rtsp.sub)}">${escapeHtml(rtsp.sub)}</span>
            <button type="button" class="row-action-btn copy-btn" data-copy="${escapeHtml(rtsp.sub)}" title="Sao chép RTSP Sub">
              <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2"><rect x="9" y="9" width="13" height="13" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>
            </button>
          </div>`;
          break;
        case 'online':
          if (cam.online === true) {
            td.innerHTML = `<span class="pill pill-ok mono">Online · ${cam.latencyMs || 1}ms</span>`;
          } else if (cam.online === false) {
            td.innerHTML = '<span class="pill pill-err">Offline</span>';
          } else {
            td.innerHTML = '<span class="pill pill-neutral">Chưa kiểm tra</span>';
          }
          break;
        case 'status': td.innerHTML = status; break;
        default: td.textContent = '-';
      }
      tr.appendChild(td);
    });
    tbody.appendChild(tr);
  }

  tbody.querySelectorAll('.row-check').forEach((cb) => {
    cb.addEventListener('change', (e) => {
      if (e.target.checked) state.selectedIds.add(e.target.dataset.id);
      else state.selectedIds.delete(e.target.dataset.id);
      renderTable();
    });
  });

  tbody.querySelectorAll('.copy-btn').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const text = btn.dataset.copy || '';
      try {
        await navigator.clipboard.writeText(text);
        showToast(`Đã sao chép: ${text.length > 44 ? `${text.slice(0, 44)}...` : text}`, 'ok');
      } catch (_) {
        showToast(text, 'info');
      }
    });
  });

  tbody.querySelectorAll('.snap-btn').forEach((btn) => {
    btn.addEventListener('click', () => openSnapshotModal(btn.dataset.id));
  });

  tbody.querySelectorAll('.auth-btn').forEach((btn) => {
    btn.addEventListener('click', () => openCamAuthModal(btn.dataset.id));
  });

  tbody.querySelectorAll('.osd-edit').forEach((inp) => {
    inp.addEventListener('input', (e) => {
      const cam = state.cameras.find((c) => c.id === e.target.dataset.id);
      if (cam) cam.newOsdName = e.target.value;
    });
  });

  tbody.querySelectorAll('.camera-type-select').forEach((select) => {
    select.addEventListener('change', (event) => {
      const cam = state.cameras.find((item) => item.id === event.target.dataset.id);
      if (!cam) return;
      cam.cameraType = event.target.value;
      cam.trackingState = event.target.value === 'fixed' ? 'not_applicable' : 'unknown';
      cam.trackingEnabled = null;
      cam.trackingReason = '';
      renderTable();
    });
  });

  tbody.querySelectorAll('.tracking-channel-input').forEach((input) => {
    input.addEventListener('change', (event) => {
      const channel = Number(event.target.value);
      if (!Number.isInteger(channel) || channel < 1 || channel > 255) {
        event.target.value = '1';
        addLog('Kênh PTZ không hợp lệ; đã đặt lại về kênh 1.', 'err');
        return;
      }
      const cam = state.cameras.find((item) => item.id === event.target.dataset.id);
      if (cam) cam.trackingChannel = channel;
    });
  });

  updateButtons();
}

// =========================================================================
// Modals (Snapshot, Manual IP, Per-Camera Credentials)
// =========================================================================
function closeModal(id) {
  el(id).classList.add('hidden');
  if (id === 'snapshotModal' && state.activeSnapBlobUrl) {
    URL.revokeObjectURL(state.activeSnapBlobUrl);
    state.activeSnapBlobUrl = null;
  }
}

document.querySelectorAll('[data-close]').forEach((btn) => {
  btn.addEventListener('click', () => closeModal(btn.dataset.close));
});

document.querySelectorAll('.modal-backdrop').forEach((backdrop) => {
  backdrop.addEventListener('click', (e) => {
    if (e.target === backdrop) closeModal(backdrop.id);
  });
});

document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') {
    ['snapshotModal', 'manualIpModal', 'camAuthModal', 'projectModal'].forEach(closeModal);
  }
});

// Snapshot Modal
async function loadSnapshotForCamera(cam) {
  el('snapSpinner').classList.remove('hidden');
  el('snapImage').classList.add('hidden');
  el('snapError').classList.add('hidden');
  el('btnSnapDownload').classList.add('hidden');

  if (state.activeSnapBlobUrl) {
    URL.revokeObjectURL(state.activeSnapBlobUrl);
    state.activeSnapBlobUrl = null;
  }

  try {
    const res = await fetch('/api/camera/snapshot', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ camera: cam, auth: getGlobalAuth() })
    });
    if (!res.ok) {
      const errData = await res.json().catch(() => ({}));
      throw new Error(errData.error || `HTTP ${res.status}`);
    }
    const blob = await res.blob();
    const objUrl = URL.createObjectURL(blob);
    state.activeSnapBlobUrl = objUrl;
    el('snapImage').src = objUrl;
    el('snapImage').classList.remove('hidden');
    el('btnSnapDownload').href = objUrl;
    el('btnSnapDownload').download = `snapshot-${(cam.displayIp || cam.ip).replace(/\./g, '_')}.jpg`;
    el('btnSnapDownload').classList.remove('hidden');
  } catch (err) {
    el('snapError').textContent = `Không tải được ảnh: ${err.message}`;
    el('snapError').classList.remove('hidden');
  } finally {
    el('snapSpinner').classList.add('hidden');
  }
}

function openSnapshotModal(camId) {
  const cam = state.cameras.find((c) => c.id === camId);
  if (!cam) return;
  state.activeSnapCamId = camId;
  el('snapModalTitle').textContent = `Ảnh chụp nhanh — ${cam.displayIp || cam.ip}`;
  el('snapModalMeta').textContent = [cam.brand || cam.manufacturer, cam.model, cam.mac].filter(Boolean).join(' · ') || 'IP Camera';
  el('snapOsdInput').value = cam.newOsdName || cam.osdName || cam.name || '';
  el('snapshotModal').classList.remove('hidden');
  loadSnapshotForCamera(cam);
}

el('btnSnapReload').addEventListener('click', () => {
  const cam = state.cameras.find((c) => c.id === state.activeSnapCamId);
  if (cam) loadSnapshotForCamera(cam);
});

el('btnSnapSaveOsd').addEventListener('click', async () => {
  const cam = state.cameras.find((c) => c.id === state.activeSnapCamId);
  if (!cam) return;
  const newName = el('snapOsdInput').value.trim();
  if (!newName) return showToast('Vui lòng nhập tên OSD', 'err');
  cam.newOsdName = newName;
  const btn = el('btnSnapSaveOsd');
  btn.classList.add('is-loading');
  try {
    const data = await apiPost('/api/batch/osd', {
      cameras: [cam],
      config: { enableDisplay: el('osdEnableDisplay').checked },
      auth: getGlobalAuth()
    });
    applyResultToState(data.results, (c, r) => {
      if (r.channelName) c.osdName = r.channelName;
    });
    recordHistory('Đổi OSD nhanh từ Snapshot', data.results?.[0]?.success ? 1 : 0, data.results?.[0]?.success ? 0 : 1, `${cam.ip} → ${newName}`);
  } catch (err) {
    showToast(`Lỗi lưu OSD: ${err.message}`, 'err');
  } finally {
    btn.classList.remove('is-loading');
  }
});

// Manual IP Modal
el('btnManualIp').addEventListener('click', () => {
  el('manualDefaultPort').value = el('globalPort').value || '80';
  el('manualIpModal').classList.remove('hidden');
  el('manualIpTextarea').focus();
});

el('btnManualIpConfirm').addEventListener('click', () => {
  const raw = el('manualIpTextarea').value || '';
  const defaultPort = Number(el('manualDefaultPort').value) || 80;
  const brand = el('manualBrandSelect').value;
  const lines = raw.split(/[\r\n,;]+/).map((s) => s.trim()).filter(Boolean);
  let added = 0;

  for (const line of lines) {
    const [ipPart, portPart] = line.split(':');
    const ip = (ipPart || '').trim();
    const port = portPart ? Number(portPart) : defaultPort;
    if (!isValidIp(ip)) continue;
    if (state.cameras.some((c) => c.ip === ip && (c.port || 80) === port)) continue;

    const proto = brand ? brand.toLowerCase() : 'onvif';
    const cam = {
      id: `${ip}:${port}`,
      ip,
      port,
      httpPort: port,
      xaddr: `http://${ip}:${port}/onvif/device_service`,
      name: brand ? `${brand} ${ip}` : `Camera ${ip}`,
      brand,
      manufacturer: brand,
      prefixLength: 24,
      openPorts: [port],
      onvifSupported: proto === 'onvif',
      detectedProtocol: proto,
      protocolOverride: brand ? proto : 'auto',
      cameraType: 'unknown',
      trackingState: 'unknown',
      trackingChannel: 1,
      discoverySource: 'Thêm thủ công'
    };
    state.cameras.push(cam);
    state.selectedIds.add(cam.id);
    added++;
  }

  if (added > 0) {
    recalcOsdNames();
    renderTable();
    addLog(`Đã thêm thủ công ${added} địa chỉ IP vào danh sách.`, 'ok');
    showToast(`Đã thêm ${added} camera thủ công`, 'ok');
    el('manualIpTextarea').value = '';
    closeModal('manualIpModal');
  } else {
    showToast('Không có địa chỉ IP hợp lệ mới nào được thêm', 'err');
  }
});

// Per-Camera Credentials Modal
function openCamAuthModal(camId) {
  const cam = state.cameras.find((c) => c.id === camId);
  if (!cam) return;
  state.activeAuthCamId = camId;
  el('camAuthMeta').textContent = `${cam.displayIp || cam.ip} · ${cam.model || cam.brand || 'IP Camera'}`;
  el('camAuthUser').value = cam.username || '';
  el('camAuthPass').value = cam.password || '';
  el('camAuthPort').value = String(cam.httpPort || cam.port || 80);
  el('camAuthProto').value = cam.protocolOverride || 'auto';
  el('camAuthCustomIp').value = cam.customNewIp || '';
  el('camAuthModal').classList.remove('hidden');
}

el('btnCamAuthSave').addEventListener('click', () => {
  const cam = state.cameras.find((c) => c.id === state.activeAuthCamId);
  if (!cam) return;
  const customIp = el('camAuthCustomIp').value.trim();
  if (customIp && !isValidIp(customIp)) {
    return showToast('IP đích tùy chỉnh không hợp lệ', 'err');
  }
  const port = Number(el('camAuthPort').value) || 80;
  cam.username = el('camAuthUser').value.trim();
  cam.password = el('camAuthPass').value;
  cam.port = port;
  cam.httpPort = port;
  cam.protocolOverride = el('camAuthProto').value;
  cam.customNewIp = customIp;
  renderTable();
  closeModal('camAuthModal');
  showToast(`Đã lưu cấu hình riêng cho ${cam.displayIp || cam.ip}`, 'ok');
});

el('btnCamAuthReset').addEventListener('click', () => {
  const cam = state.cameras.find((c) => c.id === state.activeAuthCamId);
  if (!cam) return;
  cam.username = '';
  cam.password = '';
  cam.protocolOverride = 'auto';
  cam.customNewIp = '';
  renderTable();
  closeModal('camAuthModal');
  showToast('Đã đặt lại về cấu hình chung', 'info');
});

// =========================================================================
// CSV Import & Export + Sample Template
// =========================================================================
function parseCsvRows(text) {
  const clean = text.replace(/^\uFEFF/, '');
  const lines = clean.split(/\r?\n/).filter((l) => l.trim() !== '');
  if (!lines.length) return [];
  const delim = lines[0].includes(';') && !lines[0].includes(',') ? ';' : ',';
  const parseLine = (line) => {
    const fields = [];
    let cur = '';
    let inQuotes = false;
    for (let i = 0; i < line.length; i++) {
      const ch = line[i];
      if (inQuotes) {
        if (ch === '"' && line[i + 1] === '"') { cur += '"'; i++; }
        else if (ch === '"') inQuotes = false;
        else cur += ch;
      } else if (ch === '"') {
        inQuotes = true;
      } else if (ch === delim) {
        fields.push(cur.trim());
        cur = '';
      } else {
        cur += ch;
      }
    }
    fields.push(cur.trim());
    return fields;
  };
  return lines.map(parseLine);
}

el('btnCsvTemplate').addEventListener('click', () => {
  const sample = '\uFEFF' + [
    'IP,MAC,NewIP,NewOSD,Gateway,Username,Password',
    '192.168.1.64,C0:56:E3:10:20:01,192.168.2.101,K894 - Cong chinh,192.168.2.1,admin,',
    '192.168.1.108,E0:BA:AD:20:30:02,192.168.2.102,K894 - Nha xe,192.168.2.1,admin,'
  ].join('\r\n');
  downloadBlob(sample, 'text/csv;charset=utf-8;', 'MyToolCamera-Mau-Import.csv');
  showToast('Đã tải tệp mẫu CSV', 'ok');
});

el('btnImportCsv').addEventListener('click', () => el('csvFileInput').click());
el('csvFileInput').addEventListener('change', async (e) => {
  const file = e.target.files?.[0];
  e.target.value = '';
  if (!file) return;
  try {
    const text = await file.text();
    const rows = parseCsvRows(text);
    if (rows.length < 2) return showToast('Tệp CSV không có dữ liệu', 'err');

    const headers = rows[0].map((h) => h.toLowerCase().replace(/[^a-z0-9]/g, ''));
    const colIdx = (names) => headers.findIndex((h) => names.includes(h));
    const iIp = colIdx(['ip', 'currentip', 'ipcu', 'iphientai']);
    const iMac = colIdx(['mac', 'macaddress']);
    const iNewIp = colIdx(['newip', 'ipmoi', 'targetip']);
    const iNewOsd = colIdx(['newosd', 'tenosd', 'tenosdmoi', 'osd']);
    const iGw = colIdx(['gateway', 'gw']);
    const iUser = colIdx(['user', 'username', 'taikhoan']);
    const iPass = colIdx(['pass', 'password', 'matkhau']);

    let matched = 0;
    let created = 0;
    for (let r = 1; r < rows.length; r++) {
      const cols = rows[r];
      const ip = iIp >= 0 ? cols[iIp] : '';
      const mac = iMac >= 0 ? cols[iMac].toUpperCase().replace(/-/g, ':') : '';
      const newIp = iNewIp >= 0 ? cols[iNewIp] : '';
      const newOsd = iNewOsd >= 0 ? cols[iNewOsd] : '';
      const gw = iGw >= 0 ? cols[iGw] : '';
      const user = iUser >= 0 ? cols[iUser] : '';
      const pass = iPass >= 0 ? cols[iPass] : '';

      let cam = state.cameras.find((c) => (mac && c.mac && c.mac.toUpperCase() === mac) || (ip && (c.ip === ip || c.displayIp === ip)));
      if (!cam && isValidIp(ip)) {
        cam = {
          id: ip,
          ip,
          port: Number(el('globalPort').value) || 80,
          httpPort: Number(el('globalPort').value) || 80,
          xaddr: `http://${ip}:${Number(el('globalPort').value) || 80}/onvif/device_service`,
          name: newOsd || `Camera ${ip}`,
          mac,
          prefixLength: 24,
          cameraType: 'unknown',
          trackingState: 'unknown',
          trackingChannel: 1,
          discoverySource: 'Nhập từ CSV'
        };
        state.cameras.push(cam);
        created++;
      } else if (cam) {
        matched++;
      }

      if (cam) {
        if (newIp && isValidIp(newIp)) cam.customNewIp = newIp;
        if (newOsd) cam.newOsdName = newOsd;
        if (gw && isValidIp(gw)) cam.gateway = gw;
        if (user) cam.username = user;
        if (pass) cam.password = pass;
        state.selectedIds.add(cam.id);
      }
    }

    renderTable();
    addLog(`Đã nhập CSV "${file.name}": khớp ${matched} cam sẵn có, thêm mới ${created} cam.`, 'ok');
    showToast(`Nhập CSV xong: ${matched} khớp, ${created} thêm mới`, 'ok');
  } catch (err) {
    showToast(`Lỗi đọc CSV: ${err.message}`, 'err');
  }
});

// Export CSV (UTF-8 BOM for clean Vietnamese in Excel)
el('btnExportCsv').addEventListener('click', () => {
  if (!state.cameras.length) return;
  const csvEscape = (v) => `"${String(v ?? '').replace(/"/g, '""')}"`;
  const header = ['IP', 'Port', 'Gateway', 'Hang', 'Model', 'Serial', 'MAC', 'Ten OSD', 'Loai Camera', 'Tracking', 'RTSP Main', 'Online', 'Nguon phat hien', 'Trang thai'];
  const rows = state.cameras.map((c) => {
    const rtsp = buildLocalRtspPreview(c);
    return [
      c.displayIp || c.ip,
      c.httpPort || c.port || 80,
      c.gateway || '',
      c.brand || c.manufacturer || '',
      c.model || '',
      c.serialNumber || '',
      c.mac || '',
      c.newOsdName || c.osdName || c.name || '',
      getCameraType(c),
      c.trackingState || '',
      rtsp.main,
      c.online === true ? `Online (${c.latencyMs || 1}ms)` : c.online === false ? 'Offline' : '',
      c.discoverySource || '',
      c.lastResult ? c.lastResult.message : ''
    ].map(csvEscape).join(',');
  });

  const csv = '\uFEFF' + [header.join(','), ...rows].join('\r\n');
  const siteSlug = (el('siteNameInput').value.trim() || 'MyToolCamera').replace(/[^a-zA-Z0-9_-]+/g, '-');
  downloadBlob(csv, 'text/csv;charset=utf-8;', `${siteSlug}-${fileStamp()}.csv`);
  showToast(`Đã xuất ${state.cameras.length} camera ra file CSV`, 'ok');
  addLog(`Đã xuất danh sách ${state.cameras.length} camera ra tệp CSV.`, 'ok');
});

// Export native Excel (.xlsx) with 2 formatted sheets
async function exportExcelWorkbook(triggerBtn) {
  if (!state.cameras.length) return;
  return runBusyTask(triggerBtn, async () => {
    const siteName = el('siteNameInput').value.trim() || 'Công trình chung';
    const payloadCameras = state.cameras.map((c) => {
      const rtsp = buildLocalRtspPreview(c);
      return {
        ...c,
        rtspMain: c.rtspMain || rtsp.main,
        rtspSub: c.rtspSub || rtsp.sub,
        lastStatus: c.lastResult ? c.lastResult.message : ''
      };
    });

    const res = await fetch('/api/export/xlsx', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        siteName,
        cameras: payloadCameras,
        auth: getGlobalAuth()
      })
    });
    if (!res.ok) {
      const errData = await res.json().catch(() => ({}));
      throw new Error(errData.error || `HTTP ${res.status}`);
    }

    const blob = await res.blob();
    const disp = res.headers.get('Content-Disposition') || '';
    const match = disp.match(/filename="([^"]+)"/i);
    const filename = match ? match[1] : `MyToolCamera-${fileStamp()}.xlsx`;
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);

    showToast(`Đã xuất file Excel (${state.cameras.length} thiết bị)`, 'ok');
    addLog(`Đã xuất tệp Excel "${filename}" (${state.cameras.length} camera, 2 sheet).`, 'ok');
    recordHistory('Xuất báo cáo Excel (.xlsx)', state.cameras.length, 0, filename);
  });
}

el('btnExportXlsx').addEventListener('click', () => exportExcelWorkbook(el('btnExportXlsx')));
if (el('btnExportXlsxTab')) {
  el('btnExportXlsxTab').addEventListener('click', () => exportExcelWorkbook(el('btnExportXlsxTab')));
}

// Search, Filter & Log controls
el('searchInput').addEventListener('input', (e) => {
  state.searchQuery = e.target.value || '';
  renderTable();
});
el('brandFilter').addEventListener('change', (e) => {
  state.brandFilter = e.target.value || 'all';
  renderTable();
});
el('btnClearLog').addEventListener('click', () => { el('logBox').innerHTML = ''; });
el('btnCopyLog').addEventListener('click', async () => {
  const text = el('logBox').innerText || '';
  if (!text.trim()) return;
  try {
    await navigator.clipboard.writeText(text);
    showToast('Đã sao chép nhật ký thao tác', 'ok');
  } catch (_) {}
});

// Live preview IP mới
['dstO1', 'dstO2', 'dstO3', 'dstGateway', 'dstDhcp'].forEach((id) => {
  el(id).addEventListener('input', () => {
    const isDhcp = el('dstDhcp').checked;
    ['dstO1', 'dstO2', 'dstO3', 'dstStartIp', 'dstMask', 'dstGateway', 'dstDns1', 'dstDns2'].forEach((f) => {
      el(f).disabled = isDhcp;
    });
    renderTable();
  });
});

['dstO1', 'dstO2', 'dstO3'].forEach((id) => {
  el(id).addEventListener('change', () => {
    el('dstGateway').value = `${getTargetPrefix3()}.1`;
    renderTable();
  });
});

// =========================================================================
// Interfaces, SSE & Scan
// =========================================================================
async function loadInterfaces() {
  try {
    const res = await fetch('/api/interfaces');
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const data = await res.json();
    state.interfaces = data.interfaces || [];
    const select = el('nicSelect');
    select.innerHTML = '';

    const allOpt = document.createElement('option');
    allOpt.value = 'ALL';
    allOpt.textContent = 'Tất cả card mạng (SADP + ONVIF)';
    select.appendChild(allOpt);

    for (const nic of state.interfaces) {
      const opt = document.createElement('option');
      opt.value = nic.address;
      opt.textContent = `${nic.name}${nic.isVirtual ? ' [Ảo]' : ''} (${nic.address})`;
      select.appendChild(opt);
    }

    const firstPhys = state.interfaces.find((n) => !n.isVirtual) || state.interfaces[0];
    if (firstPhys) {
      const p = firstPhys.address.split('.');
      el('srcO1').value = p[0];
      el('srcO2').value = p[1];
      el('srcO3').value = p[2];
      el('onlyGatewayInput').value = `${p[0]}.${p[1]}.${p[2]}.1`;
    }
    updateConnSummary();
  } catch (err) {
    addLog(`Không tải được danh sách card mạng: ${err.message}`, 'err');
  }
}

el('nicSelect').addEventListener('change', () => {
  const nic = state.interfaces.find((n) => n.address === el('nicSelect').value);
  if (nic) {
    const p = nic.address.split('.');
    el('srcO1').value = p[0];
    el('srcO2').value = p[1];
    el('srcO3').value = p[2];
    updateConnSummary();
  }
});

const evtSource = new EventSource('/api/scan/progress');
evtSource.onmessage = (event) => {
  try {
    const data = JSON.parse(event.data);
    if (data.phase === 'connected') return;
    if (data.phase === 'aborted') {
      el('progressFill').style.width = '0%';
      el('progressCounter').textContent = 'Đã dừng';
      return;
    }
    el('progressFill').style.width = `${data.percent || 0}%`;
    if (typeof data.scanned === 'number' && typeof data.total === 'number') {
      el('progressCounter').textContent = `${data.scanned}/${data.total}`;
    } else if (data.phase === 'done') {
      el('progressCounter').textContent = `${state.cameras.length}/${state.cameras.length}`;
    }
  } catch (_) {}
};

el('btnScan').addEventListener('click', async () => {
  if (state.scanning || state.busy) return;
  state.scanning = true;
  updateButtons();
  el('progressFill').style.width = '10%';
  const subnetIp = `${el('srcO1').value}.${el('srcO2').value}.${el('srcO3').value}.1`;
  const startHost = Number(el('srcFrom').value) || 1;
  const endHost = Number(el('srcTo').value) || 254;
  el('progressCounter').textContent = `0/${Math.max(1, endHost - startHost + 1)}`;
  addLog(`Đang quét SADP + ONVIF và dải ${el('srcO1').value}.${el('srcO2').value}.${el('srcO3').value}.${startHost}-${endHost}...`);

  try {
    const data = await apiPost('/api/scan', {
      localIp: el('nicSelect').value,
      subnetIp,
      prefixLength: 24,
      startHost,
      endHost,
      enablePortScan: el('enablePortScan').checked,
      httpPortOverride: Number(el('globalPort').value) || 80,
      auth: getGlobalAuth()
    });

    const portOverride = Number(el('globalPort').value);
    state.cameras = (data.cameras || []).map((c) => ({
      ...c,
      port: c.port || portOverride || 80,
      trackingState: c.trackingState || (c.trackingEnabled === true ? 'enabled' : c.trackingEnabled === false ? 'disabled' : 'unknown'),
      cameraType: c.cameraType || 'unknown'
    }));
    recalcOsdNames();
    state.selectedIds = new Set(state.cameras.map((c) => c.id));
    el('progressFill').style.width = '100%';
    el('progressCounter').textContent = `${state.cameras.length}/${state.cameras.length}`;
    renderTable();
    addLog(`Quét xong: tìm thấy ${state.cameras.length} camera.`, 'ok');
    showToast(`Tìm thấy ${state.cameras.length} camera trên mạng LAN`, state.cameras.length > 0 ? 'ok' : 'info');
    recordHistory('Quét mạng LAN', state.cameras.length, 0, `${el('srcO1').value}.${el('srcO2').value}.${el('srcO3').value}.${startHost}-${endHost}`);
  } catch (err) {
    addLog(`Lỗi quét: ${err.message}`, 'err');
    showToast(`Lỗi quét: ${err.message}`, 'err');
  } finally {
    state.scanning = false;
    updateButtons();
  }
});

el('btnStop').addEventListener('click', async () => {
  try {
    await fetch('/api/scan/stop', { method: 'POST' });
    addLog('Đã gửi yêu cầu dừng quét.', 'info');
    showToast('Đã dừng lượt quét', 'info');
  } catch (err) {
    addLog(`Không thể dừng quét: ${err.message}`, 'err');
  } finally {
    state.scanning = false;
    updateButtons();
  }
});

el('checkAll').addEventListener('change', (e) => {
  const visible = getFilteredCameras();
  if (e.target.checked) visible.forEach((c) => state.selectedIds.add(c.id));
  else visible.forEach((c) => state.selectedIds.delete(c.id));
  renderTable();
});

function applyResultToState(results, onSuccess) {
  let ok = 0;
  let fail = 0;
  for (const r of results || []) {
    if (r.success) ok++;
    else fail++;
    const cam = state.cameras.find((c) => c.id === r.id);
    if (cam) {
      if (r.success && onSuccess) onSuccess(cam, r);
      cam.lastResult = { success: r.success, message: r.message };
    }
    addLog(`${r.currentIp || r.ip}: ${r.message}`, r.success ? 'ok' : 'err');
  }
  renderTable();
  if (ok > 0 || fail > 0) {
    showToast(`Hoàn tất: ${ok} thành công${fail > 0 ? `, ${fail} lỗi` : ''}`, fail === 0 ? 'ok' : 'err');
  }
  return { ok, fail };
}

// =========================================================================
// Batch Operations (Tabs 1 - 8)
// =========================================================================

// Tab 1: Batch IP
el('btnApplyIp').addEventListener('click', () => runBusyTask(el('btnApplyIp'), async () => {
  const selected = getSelectedCameras();
  if (!selected.length) return;
  addLog(`Đang đổi IP (${state.ipMode === 'sequential' ? 'tăng tuần tự' : 'giữ đuôi cũ'}) cho ${selected.length} camera...`);
  const data = await apiPost('/api/batch/ip/apply', {
    cameras: selected,
    localIp: el('nicSelect').value,
    config: {
      mode: state.ipMode,
      startIp: el('dstStartIp').value.trim(),
      targetPrefix3: getTargetPrefix3(),
      subnetMask: el('dstMask').value.trim(),
      gateway: el('dstGateway').value.trim(),
      dns: el('dstDns1').value.trim(),
      dns2: el('dstDns2').value.trim(),
      dhcp: el('dstDhcp').checked
    },
    auth: getGlobalAuth()
  });
  const stats = applyResultToState(data.results, (cam, r) => {
    cam.dhcp = Boolean(r.dhcp);
    cam.customNewIp = '';
    if (r.prefixLength) cam.prefixLength = r.prefixLength;
    if (r.dhcp) {
      cam.gateway = '';
    } else if (r.newIp && !r.newIp.startsWith('DHCP')) {
      cam.ip = r.newIp;
      if (r.gateway) cam.gateway = r.gateway;
      cam.xaddr = replaceUrlHost(cam.xaddr, r.newIp);
      cam.ptzXAddr = replaceUrlHost(cam.ptzXAddr, r.newIp);
      cam.mediaXAddr = replaceUrlHost(cam.mediaXAddr, r.newIp);
      cam.analyticsXAddr = replaceUrlHost(cam.analyticsXAddr, r.newIp);
    }
  });
  recordHistory('Đổi IP hàng loạt', stats.ok, stats.fail, el('dstDhcp').checked ? 'DHCP' : (state.ipMode === 'sequential' ? `Từ ${el('dstStartIp').value.trim()}` : `${getTargetPrefix3()}.x`));
}));

// Tab 1: Gateway Only
el('btnChangeGateway').addEventListener('click', () => runBusyTask(el('btnChangeGateway'), async () => {
  const selected = getSelectedCameras();
  if (!selected.length) return;
  const gateway = el('onlyGatewayInput').value.trim();
  addLog(`Đang đổi Gateway → ${gateway} cho ${selected.length} camera...`);
  const data = await apiPost('/api/batch/gateway', { cameras: selected, gateway, auth: getGlobalAuth() });
  const stats = applyResultToState(data.results, (cam) => { cam.gateway = gateway; });
  recordHistory('Đổi riêng Gateway', stats.ok, stats.fail, gateway);
}));

// Tab 2: Batch Password
el('btnApplyPass').addEventListener('click', () => runBusyTask(el('btnApplyPass'), async () => {
  const p1 = el('newPass1').value;
  const p2 = el('newPass2').value;
  if (!p1 || p1 !== p2) {
    addLog('Mật khẩu mới không khớp hoặc đang trống!', 'err');
    showToast('Mật khẩu mới không khớp hoặc đang trống!', 'err');
    return;
  }
  const selected = getSelectedCameras();
  if (!selected.length) return;
  addLog(`Đang đổi mật khẩu cho ${selected.length} camera...`);
  const data = await apiPost('/api/batch/password', {
    cameras: selected,
    config: { newPassword: p1, delaySeconds: Number(el('passDelay').value) || 0 },
    auth: getGlobalAuth()
  });
  let successCount = 0;
  const stats = applyResultToState(data.results, (cam) => {
    successCount++;
    cam.password = p1;
    if (!cam.username) cam.username = el('globalUser').value.trim();
  });
  if (successCount > 0 && successCount === state.cameras.length) {
    el('globalPass').value = p1;
    addLog('Đã đồng bộ mật khẩu mới vào ô mật khẩu chung.', 'info');
  }
  recordHistory('Đổi mật khẩu hàng loạt', stats.ok, stats.fail);
}));

// Tab 2: Batch Activate
el('btnActivateCams').addEventListener('click', () => runBusyTask(el('btnActivateCams'), async () => {
  const password = el('activatePass').value;
  if (!password) {
    showToast('Vui lòng nhập mật khẩu kích hoạt!', 'err');
    return;
  }
  const selected = getSelectedCameras();
  if (!selected.length) return;
  addLog(`Đang kích hoạt (Activate) cho ${selected.length} camera...`);
  const data = await apiPost('/api/batch/activate', {
    cameras: selected,
    localIp: el('nicSelect').value,
    config: { password }
  });
  const stats = applyResultToState(data.results, (cam) => {
    cam.activated = true;
    cam.password = password;
    if (!cam.username) cam.username = 'admin';
  });
  recordHistory('Kích hoạt camera mới', stats.ok, stats.fail);
}));

// Tab 3: Time Sync
el('btnSyncTime').addEventListener('click', () => runBusyTask(el('btnSyncTime'), async () => {
  const selected = getSelectedCameras();
  if (!selected.length) return;
  const gmtOffset = parseGmtOffset();
  const localIso = new Date(Date.now() + gmtOffset * 3600000).toISOString().slice(0, 19);
  addLog(`Đang đồng bộ giờ (${formatGmtLabel(gmtOffset)}) cho ${selected.length} camera...`);
  const data = await apiPost('/api/batch/time', {
    cameras: selected,
    config: { gmtOffset, localIso },
    auth: getGlobalAuth()
  });
  const stats = applyResultToState(data.results);
  recordHistory('Đồng bộ giờ', stats.ok, stats.fail, formatGmtLabel(gmtOffset));
}));

// Tab 4: Video Config
el('btnApplyVideo').addEventListener('click', () => runBusyTask(el('btnApplyVideo'), async () => {
  const selected = getSelectedCameras();
  if (!selected.length) return;
  addLog(`Đang cấu hình FPS & Bitrate cho ${selected.length} camera...`);
  const data = await apiPost('/api/batch/video', {
    cameras: selected,
    config: {
      mainFps: Number(el('mainFps').value),
      mainBitrate: Number(el('mainBitrate').value),
      mainIframe: Number(el('mainIframe').value),
      bitrateType: el('bitrateType').value,
      subFps: Number(el('subFps').value),
      subBitrate: Number(el('subBitrate').value),
      subIframe: Number(el('subIframe').value),
      subCodec: el('subCodec').value,
      changeIframe: el('changeIframe').checked,
      disableDynAnalysis: el('disableDynAnalysis').checked,
      disableMotionEvent: el('disableMotionEvent').checked
    },
    auth: getGlobalAuth()
  });
  const stats = applyResultToState(data.results);
  recordHistory('Cấu hình Video FPS/Bitrate', stats.ok, stats.fail, `${el('mainFps').value}fps / ${el('mainBitrate').value}K`);
}));

// Tab 5: OSD
el('btnRecalcOsd').addEventListener('click', () => {
  recalcOsdNames();
  renderTable();
  addLog('Đã tính lại tên OSD mới cho danh sách camera.');
  showToast('Đã tính lại tên OSD mới', 'info');
});

el('btnApplyOsd').addEventListener('click', () => runBusyTask(el('btnApplyOsd'), async () => {
  const selected = getSelectedCameras();
  if (!selected.length) return;
  addLog(`Đang cập nhật tên OSD cho ${selected.length} camera...`);
  const data = await apiPost('/api/batch/osd', {
    cameras: selected,
    config: { enableDisplay: el('osdEnableDisplay').checked },
    auth: getGlobalAuth()
  });
  const stats = applyResultToState(data.results, (cam, r) => {
    if (r.channelName) cam.osdName = r.channelName;
  });
  recordHistory('Đổi tên OSD hàng loạt', stats.ok, stats.fail);
}));

// Tab 6: Tracking
async function refreshTrackingStatus() {
  return runBusyTask(el('btnRefreshTracking'), async () => {
    const selected = getSelectedCameras();
    if (!selected.length) return;
    const protoOverride = el('trackingProtoOverride').value;
    const payloadCams = selected.map((c) => ({
      ...c,
      protocolOverride: protoOverride !== 'auto' ? protoOverride : c.protocolOverride
    }));
    addLog(`Đang đọc trạng thái Tracking của ${selected.length} camera...`);
    const data = await apiPost('/api/batch/tracking/status', { cameras: payloadCams, auth: getGlobalAuth() });
    let ok = 0;
    for (const r of data.results || []) {
      if (r.supported) ok++;
      const cam = state.cameras.find((c) => c.id === r.id);
      if (cam) {
        if (r.deviceInfo) {
          cam.manufacturer = r.deviceInfo.manufacturer || cam.manufacturer;
          cam.model = r.deviceInfo.model || cam.model;
          cam.firmwareVersion = r.deviceInfo.firmwareVersion || cam.firmwareVersion;
          cam.serialNumber = r.deviceInfo.serialNumber || cam.serialNumber;
          cam.name = r.deviceInfo.deviceName || cam.name;
        }
        cam.trackingEnabled = r.supported ? r.enabled : null;
        cam.trackingState = r.state || (r.supported ? (r.enabled ? 'enabled' : 'disabled') : 'unknown');
        cam.trackingReason = r.reason || '';
        const stateText = r.supported
          ? `Tracking đang ${r.enabled ? 'BẬT' : 'TẮT'}${r.protocol ? ` (${r.protocol})` : ''}`
          : (r.reason || 'Không đọc được trạng thái tracking');
        cam.lastResult = { success: r.supported, message: stateText };
        addLog(`${cam.displayIp || cam.ip}: ${stateText}`, r.supported ? 'ok' : 'err');
      }
    }
    renderTable();
    showToast(`Đã đọc trạng thái Tracking (${ok}/${(data.results || []).length} hỗ trợ)`, ok > 0 ? 'ok' : 'info');
  });
}

async function runBatchTracking(enabled) {
  const btn = enabled ? el('btnTabTrackOn') : el('btnTabTrackOff');
  return runBusyTask(btn, async () => {
    const allSelected = getSelectedCameras();
    const fixedCount = allSelected.filter((c) => getCameraType(c) === 'fixed').length;
    const selected = allSelected.filter((c) => getCameraType(c) !== 'fixed');
    if (!selected.length) {
      addLog('Các camera đã chọn đều là camera cố định; không có mắt PTZ để bật/tắt tracking.', 'info');
      showToast('Không có mắt PTZ nào được chọn', 'info');
      return;
    }
    if (fixedCount) addLog(`Bỏ qua ${fixedCount} camera cố định vì không có tracking PTZ.`, 'info');
    const protoOverride = el('trackingProtoOverride').value;
    const payloadCams = selected.map((c) => ({
      ...c,
      protocolOverride: protoOverride !== 'auto' ? protoOverride : c.protocolOverride
    }));

    addLog(`Đang ${enabled ? 'BẬT' : 'TẮT'} Tracking vật thể cho ${selected.length} camera...`);
    const data = await apiPost('/api/batch/tracking', { cameras: payloadCams, enabled, auth: getGlobalAuth() });
    const stats = applyResultToState(data.results, (cam, r) => {
      cam.trackingEnabled = r.enabled;
      cam.trackingState = r.enabled ? 'enabled' : 'disabled';
      cam.trackingReason = '';
    });
    for (const result of data.results || []) {
      if (result.success) continue;
      const cam = state.cameras.find((item) => item.id === result.id);
      if (!cam) continue;
      cam.trackingEnabled = null;
      cam.trackingState = 'unknown';
      cam.trackingReason = result.message;
    }
    renderTable();
    recordHistory(enabled ? 'Bật Tracking PTZ' : 'Tắt Tracking PTZ', stats.ok, stats.fail);
  });
}

el('btnTabTrackOn').addEventListener('click', () => runBatchTracking(true));
el('btnTabTrackOff').addEventListener('click', () => runBatchTracking(false));
el('btnRefreshTracking').addEventListener('click', refreshTrackingStatus);

// Motion Detection Tab
el('motionChangeSens').addEventListener('change', (e) => {
  el('motionSensInput').disabled = !e.target.checked;
});

async function refreshMotionStatus() {
  return runBusyTask(el('btnRefreshMotion'), async () => {
    const selected = getSelectedCameras();
    if (!selected.length) return;
    const protoOverride = el('motionProtoOverride').value;
    const payloadCams = selected.map((c) => ({
      ...c,
      protocolOverride: protoOverride !== 'auto' ? protoOverride : c.protocolOverride
    }));
    addLog(`Đang đọc trạng thái Motion Detection của ${selected.length} camera...`);
    const data = await apiPost('/api/batch/motion/status', { cameras: payloadCams, auth: getGlobalAuth() });
    let ok = 0;
    for (const r of data.results || []) {
      if (r.supported) ok++;
      const cam = state.cameras.find((c) => c.id === r.id);
      if (cam) {
        cam.motionEnabled = r.supported ? r.enabled : null;
        cam.motionState = r.state || (r.supported ? (r.enabled ? 'enabled' : 'disabled') : 'unknown');
        cam.motionReason = r.reason || '';
        if (typeof r.dynamicAnalysis === 'boolean') cam.dynamicAnalysis = r.dynamicAnalysis;
        if (typeof r.sensitivity === 'number') cam.motionSensitivity = r.sensitivity;
        const msg = r.supported
          ? `Motion đang ${r.enabled ? 'BẬT' : 'TẮT'}${typeof r.sensitivity === 'number' ? ` · độ nhạy ${r.sensitivity}` : ''}${r.protocol ? ` (${r.protocol})` : ''}`
          : (r.reason || 'Không đọc được trạng thái Motion');
        cam.lastResult = { success: r.supported, message: msg };
        addLog(`${cam.displayIp || cam.ip}: ${msg}`, r.supported ? 'ok' : 'err');
      }
    }
    renderTable();
    showToast(`Đã đọc trạng thái Motion (${ok}/${(data.results || []).length} hỗ trợ)`, ok > 0 ? 'ok' : 'info');
  });
}

async function runBatchMotion(enabled) {
  const btn = enabled ? el('btnMotionOn') : el('btnMotionOff');
  return runBusyTask(btn, async () => {
    const selected = getSelectedCameras();
    if (!selected.length) return;
    const protoOverride = el('motionProtoOverride').value;
    const payloadCams = selected.map((c) => ({
      ...c,
      protocolOverride: protoOverride !== 'auto' ? protoOverride : c.protocolOverride
    }));
    const config = { enabled };
    const dynChoice = el('motionDynSelect').value;
    if (dynChoice === 'on') config.dynamicAnalysis = true;
    else if (dynChoice === 'off') config.dynamicAnalysis = false;
    if (el('motionChangeSens').checked) {
      config.sensitivity = Math.max(0, Math.min(100, Number(el('motionSensInput').value) || 0));
    }

    addLog(`Đang ${enabled ? 'BẬT' : 'TẮT'} Motion Detection cho ${selected.length} camera...`);
    const data = await apiPost('/api/batch/motion', {
      cameras: payloadCams,
      config,
      auth: getGlobalAuth()
    });
    const stats = applyResultToState(data.results, (cam, r) => {
      cam.motionEnabled = r.enabled;
      cam.motionState = r.enabled ? 'enabled' : 'disabled';
      cam.motionReason = '';
      if (typeof r.dynamicAnalysis === 'boolean') cam.dynamicAnalysis = r.dynamicAnalysis;
      if (typeof r.sensitivity === 'number') cam.motionSensitivity = r.sensitivity;
    });
    recordHistory(enabled ? 'Bật Motion Detection' : 'Tắt Motion Detection', stats.ok, stats.fail);
  });
}

el('btnMotionOn').addEventListener('click', () => runBatchMotion(true));
el('btnMotionOff').addEventListener('click', () => runBatchMotion(false));
el('btnRefreshMotion').addEventListener('click', refreshMotionStatus);

// Tab 7: RTSP Test & ONVIF Toggle
el('btnTestRtsp').addEventListener('click', () => runBusyTask(el('btnTestRtsp'), async () => {
  const selected = getSelectedCameras();
  if (!selected.length) return;
  addLog(`Đang kiểm tra kết nối RTSP của ${selected.length} camera...`);
  const data = await apiPost('/api/batch/rtsp/test', { cameras: selected, auth: getGlobalAuth() });
  let ok = 0;
  let fail = 0;
  for (const r of data.results || []) {
    if (r.reachable) ok++;
    else fail++;
    const cam = state.cameras.find((c) => c.id === r.id);
    if (cam) {
      cam.rtspMain = r.rtspMain;
      cam.rtspSub = r.rtspSub;
      cam.lastResult = { success: r.reachable, message: r.message };
    }
    addLog(`${r.ip}: ${r.message}`, r.reachable ? 'ok' : 'err');
  }
  renderTable();
  showToast(`RTSP: ${ok} sẵn sàng${fail > 0 ? `, ${fail} không phản hồi` : ''}`, fail === 0 ? 'ok' : 'err');
  recordHistory('Kiểm tra kết nối RTSP', ok, fail);
}));

el('btnCopyAllRtsp').addEventListener('click', async () => {
  const selected = getSelectedCameras();
  if (!selected.length) return;
  const lines = selected.map((c) => {
    const rtsp = buildLocalRtspPreview(c);
    return `${c.newOsdName || c.osdName || c.name || c.ip}\t${rtsp.main}\t${rtsp.sub}`;
  });
  try {
    await navigator.clipboard.writeText(lines.join('\n'));
    showToast(`Đã sao chép ${lines.length} cặp link RTSP`, 'ok');
  } catch (_) {}
});

async function runBatchOnvif(enabled) {
  const btn = enabled ? el('btnOnvifEnable') : el('btnOnvifDisable');
  return runBusyTask(btn, async () => {
    const selected = getSelectedCameras();
    if (!selected.length) return;
    const createUser = enabled && el('onvifCreateUser').checked;
    const onvifUsername = el('onvifUser').value.trim();
    const onvifPassword = el('onvifPass').value;
    if (createUser && (!onvifUsername || !onvifPassword)) {
      showToast('Vui lòng nhập đủ User & Password cho tài khoản ONVIF', 'err');
      return;
    }
    addLog(`Đang ${enabled ? 'BẬT' : 'TẮT'} ONVIF cho ${selected.length} camera...`);
    const data = await apiPost('/api/batch/onvif', {
      cameras: selected,
      config: { enabled, createUser, onvifUsername, onvifPassword },
      auth: getGlobalAuth()
    });
    const stats = applyResultToState(data.results, (cam) => {
      cam.onvifSupported = enabled;
    });
    recordHistory(enabled ? 'Bật ONVIF hàng loạt' : 'Tắt ONVIF hàng loạt', stats.ok, stats.fail);
  });
}

el('btnOnvifEnable').addEventListener('click', () => runBatchOnvif(true));
el('btnOnvifDisable').addEventListener('click', () => runBatchOnvif(false));

// Tab 8: Ping, Reboot, Backup & Restore
el('btnBatchPing').addEventListener('click', () => runBusyTask(el('btnBatchPing'), async () => {
  const selected = getSelectedCameras();
  if (!selected.length) return;
  addLog(`Đang kiểm tra Ping/Online cho ${selected.length} camera...`);
  const data = await apiPost('/api/batch/ping', { cameras: selected });
  let online = 0;
  let offline = 0;
  for (const r of data.results || []) {
    if (r.online) online++;
    else offline++;
    const cam = state.cameras.find((c) => c.id === r.id);
    if (cam) {
      cam.online = r.online;
      cam.latencyMs = r.latencyMs;
      cam.lastResult = { success: r.online, message: r.message };
    }
    addLog(`${r.ip}: ${r.message}`, r.online ? 'ok' : 'err');
  }
  renderTable();
  showToast(`Ping xong: ${online} Online, ${offline} Offline`, offline === 0 ? 'ok' : 'err');
  recordHistory('Ping / Kiểm tra Online', online, offline);
}));

el('btnBatchReboot').addEventListener('click', () => {
  const selected = getSelectedCameras();
  if (!selected.length) return;
  if (!window.confirm(`Bạn có chắc muốn khởi động lại (Reboot) ${selected.length} camera đã chọn không?`)) return;
  runBusyTask(el('btnBatchReboot'), async () => {
    addLog(`Đang gửi lệnh khởi động lại cho ${selected.length} camera...`);
    const data = await apiPost('/api/batch/reboot', { cameras: selected, auth: getGlobalAuth() });
    const stats = applyResultToState(data.results);
    recordHistory('Khởi động lại (Reboot)', stats.ok, stats.fail);
  });
});

el('btnBackupConfig').addEventListener('click', () => runBusyTask(el('btnBackupConfig'), async () => {
  const selected = getSelectedCameras();
  if (!selected.length) return;
  addLog(`Đang sao lưu cấu hình thực tế của ${selected.length} camera...`);
  const data = await apiPost('/api/batch/backup', { cameras: selected, auth: getGlobalAuth() });
  const entries = data.entries || [];
  let ok = 0;
  let fail = 0;
  for (const e of entries) {
    if (e.success) ok++;
    else fail++;
    const cam = state.cameras.find((c) => c.id === e.id);
    if (cam) cam.lastResult = { success: e.success, message: e.message };
    addLog(`${e.ip}: ${e.message}`, e.success ? 'ok' : 'err');
  }
  renderTable();
  const payload = {
    tool: 'MyToolCamera',
    backedUpAt: new Date().toISOString(),
    site: el('siteNameInput').value.trim() || 'Công trình chung',
    cameras: selected,
    configs: entries
  };
  const siteSlug = (payload.site).replace(/[^a-zA-Z0-9_-]+/g, '-');
  downloadBlob(JSON.stringify(payload, null, 2), 'application/json', `Backup-${siteSlug}-${fileStamp()}.json`);
  showToast(`Đã tải file sao lưu (${ok} thành công, ${fail} lỗi)`, ok > 0 ? 'ok' : 'err');
  recordHistory('Sao lưu cấu hình JSON', ok, fail);
}));

el('btnRestoreBackup').addEventListener('click', () => el('backupFileInput').click());
el('backupFileInput').addEventListener('change', async (e) => {
  const file = e.target.files?.[0];
  e.target.value = '';
  if (!file) return;
  try {
    const parsed = JSON.parse(await file.text());
    if (!Array.isArray(parsed.cameras)) throw new Error('Tệp JSON không đúng định dạng sao lưu MyToolCamera');
    if (parsed.site) el('siteNameInput').value = parsed.site;
    state.cameras = parsed.cameras;
    state.selectedIds = new Set(state.cameras.map((c) => c.id));
    renderTable();
    addLog(`Đã nạp lại ${state.cameras.length} camera từ tệp sao lưu "${file.name}".`, 'ok');
    showToast(`Đã nạp ${state.cameras.length} camera từ file sao lưu`, 'ok');
  } catch (err) {
    showToast(`Lỗi nạp file sao lưu: ${err.message}`, 'err');
  }
});

// =========================================================================
// Boot
// =========================================================================
renderPresetSelect();
renderHistory();
updateConnSummary();
renderTable();
loadInterfaces();
loadSharedStateFromBackend(true);
