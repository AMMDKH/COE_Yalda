'use strict';

// Admin dashboard for nabard-community. Plain static JS against the
// same-origin /api/admin endpoints; the bearer token lives in localStorage.

const API_BASE = '/api/admin';
const TOKEN_KEY = 'admin_token';

const CATEGORY_FA = { notice: 'اطلاعیه', activity: 'رویداد' };
const TAB_TITLE = { notice: 'اطلاعیه‌ها', activity: 'رویدادها', forum: 'انجمن' };

const $ = (id) => document.getElementById(id);

// ---- state ----------------------------------------------------------------

let currentTab = 'notice'; // notice | activity | forum
let items = []; // full unfiltered list from the server

// ---- helpers ---------------------------------------------------------------

function token() {
  return localStorage.getItem(TOKEN_KEY) || '';
}

// esc makes crawled text safe to inject into innerHTML.
function esc(s) {
  return String(s == null ? '' : s)
    .replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;').replaceAll("'", '&#39;');
}

function setHidden(el, hidden) {
  el.hidden = hidden;
}

// api() is the single fetch wrapper: attaches the bearer token, parses JSON,
// and drops back to the login screen on 401.
async function api(path, options = {}) {
  const opts = { ...options };
  opts.headers = { ...(options.headers || {}) };
  if (token()) opts.headers['Authorization'] = 'Bearer ' + token();
  if (opts.body !== undefined && typeof opts.body !== 'string') {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(opts.body);
  }
  let res;
  try {
    res = await fetch(API_BASE + path, opts);
  } catch (e) {
    throw new Error('ارتباط با سرور برقرار نشد');
  }
  let data = null;
  try { data = await res.json(); } catch (e) { /* empty body */ }
  if (res.status === 401) {
    if (path === '/login') {
      // A 401 from the login endpoint means bad credentials, not an expired
      // session: show the server's message and keep the typed password.
      throw new Error((data && data.error) || 'نام کاربری یا رمز عبور اشتباه است');
    }
    localStorage.removeItem(TOKEN_KEY);
    showLogin();
    throw new Error((data && data.error) || 'نشست منقضی شده است؛ دوباره وارد شوید');
  }
  if (!res.ok) {
    throw new Error((data && data.error) || 'خطای سرور (' + res.status + ')');
  }
  return data;
}

function toast(msg) {
  const el = $('toast');
  el.textContent = msg;
  setHidden(el, false);
  el.classList.remove('show');
  // restart the fade animation
  void el.offsetWidth;
  el.classList.add('show');
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => {
    el.classList.remove('show');
    setTimeout(() => setHidden(el, true), 300);
  }, 3000);
}

// ---- views -----------------------------------------------------------------

function showLogin() {
  setHidden($('login-view'), false);
  setHidden($('main-view'), true);
  setHidden($('modal-overlay'), true);
  $('login-password').value = '';
  $('login-username').focus();
}

function showMain() {
  setHidden($('login-view'), true);
  setHidden($('main-view'), false);
}

// ---- login -----------------------------------------------------------------

$('login-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const errEl = $('login-error');
  setHidden(errEl, true);
  try {
    const data = await api('/login', {
      method: 'POST',
      body: { username: $('login-username').value.trim(), password: $('login-password').value },
    });
    localStorage.setItem(TOKEN_KEY, data.token);
    showMain();
    await loadItems();
  } catch (err) {
    errEl.textContent = err.message;
    setHidden(errEl, false);
  }
});

$('logout-btn').addEventListener('click', () => {
  localStorage.removeItem(TOKEN_KEY);
  showLogin();
});

// ---- table -----------------------------------------------------------------

async function loadItems() {
  const data = await api('/announcements');
  items = data.items || [];
  renderTable();
}

function renderTable() {
  const rows = currentTab === 'notice'
    ? items.filter((a) => a.category !== 'activity')
    : currentTab === 'activity'
      ? items.filter((a) => a.category === 'activity')
      : [];

  $('tab-title').textContent = TAB_TITLE[currentTab];
  setHidden($('forum-placeholder'), currentTab !== 'forum');
  setHidden($('table-wrap'), currentTab === 'forum');
  setHidden($('new-post-btn'), currentTab === 'forum');

  const tbody = $('post-tbody');
  tbody.innerHTML = rows.map(rowHtml).join('');
  setHidden($('empty-state'), rows.length > 0);
}

function rowHtml(a) {
  const title = (a.titleFa || '').trim() || (a.titleEn || '').trim() || '(بدون عنوان)';
  const published = a.status === 'published';
  const cat = a.category === 'activity' ? 'activity' : 'notice';
  const date = a.publishedAt ? esc(a.publishedAt) : '';
  return '<tr>' +
    '<td><div class="cell-title">' + esc(title) + '</div>' +
      (date ? '<div class="cell-date">' + date + '</div>' : '') + '</td>' +
    '<td><span class="badge badge-cat badge-cat-' + cat + '">' + CATEGORY_FA[cat] + '</span></td>' +
    '<td><span class="badge badge-status ' + (published ? 'badge-published' : 'badge-draft') + '">' +
      (published ? 'منتشرشده' : 'پیش‌نویس') + '</span></td>' +
    '<td><div class="row-actions">' +
      '<button class="btn btn-small btn-ghost" data-act="edit" data-id="' + a.id + '">ویرایش</button>' +
      (published
        ? '<button class="btn btn-small btn-ghost" data-act="unpublish" data-id="' + a.id + '">لغو انتشار</button>'
        : '<button class="btn btn-small btn-outline-gold" data-act="publish" data-id="' + a.id + '">انتشار</button>') +
      '<button class="btn btn-small btn-danger" data-act="delete" data-id="' + a.id + '">حذف</button>' +
      '</div></td>' +
    '</tr>';
}

$('post-tbody').addEventListener('click', (e) => {
  const btn = e.target.closest('button[data-act]');
  if (!btn) return;
  const id = Number(btn.dataset.id);
  const item = items.find((a) => a.id === id);
  if (!item) return;
  switch (btn.dataset.act) {
    case 'edit': openEditModal(item); break;
    case 'publish': setStatus(item, 'published'); break;
    case 'unpublish': setStatus(item, 'draft'); break;
    case 'delete': deleteItem(item); break;
  }
});

// Publish / unpublish reuse the full PUT shape: all five fields as stored.
async function setStatus(item, status) {
  try {
    await api('/announcements/' + item.id, {
      method: 'PUT',
      body: {
        titleFa: item.titleFa || '',
        summaryFa: item.summaryFa || '',
        contentFa: item.contentFa || '',
        category: item.category || 'notice',
        status,
      },
    });
    toast(status === 'published' ? 'منتشر شد' : 'به پیش‌نویس برگشت');
    await loadItems();
  } catch (err) {
    toast(err.message);
  }
}

async function deleteItem(item) {
  const title = (item.titleFa || '').trim() || (item.titleEn || '').trim();
  if (!window.confirm('«' + title + '» حذف شود؟')) return;
  try {
    await api('/announcements/' + item.id, { method: 'DELETE' });
    toast('حذف شد');
    await loadItems();
  } catch (err) {
    toast(err.message);
  }
}

// ---- tabs ------------------------------------------------------------------

document.querySelectorAll('.tab').forEach((tab) => {
  tab.addEventListener('click', () => {
    document.querySelectorAll('.tab').forEach((t) => t.classList.remove('active'));
    tab.classList.add('active');
    currentTab = tab.dataset.tab;
    renderTable();
  });
});

// ---- create / edit modal ----------------------------------------------------

let editingStatus = 'draft'; // status of the post being edited (PUT requires it)

function openEditModal(item) {
  $('modal-title').textContent = item ? 'ویرایش پست' : 'پست جدید';
  $('post-id').value = item ? item.id : '';
  editingStatus = item ? item.status || 'draft' : 'draft';
  $('f-titleFa').value = item ? item.titleFa || '' : '';
  $('f-summaryFa').value = item ? item.summaryFa || '' : '';
  $('f-contentFa').value = item ? item.contentFa || '' : '';
  $('f-category').value = item ? (item.category || 'notice') : 'notice';
  setHidden($('form-error'), true);
  setHidden($('modal-overlay'), false);
  $('f-titleFa').focus();
}

function closeModal() {
  setHidden($('modal-overlay'), true);
}

$('new-post-btn').addEventListener('click', () => openEditModal(null));
$('cancel-btn').addEventListener('click', closeModal);
$('modal-overlay').addEventListener('click', (e) => {
  if (e.target === $('modal-overlay')) closeModal();
});
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && !$('modal-overlay').hidden) closeModal();
});

$('post-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const errEl = $('form-error');
  setHidden(errEl, true);
  const id = $('post-id').value;
  const body = {
    titleFa: $('f-titleFa').value.trim(),
    summaryFa: $('f-summaryFa').value.trim(),
    contentFa: $('f-contentFa').value.trim(),
    category: $('f-category').value,
  };
  if (!body.titleFa) {
    errEl.textContent = 'عنوان فارسی الزامی است';
    setHidden(errEl, false);
    return;
  }
  try {
    if (id) {
      await api('/announcements/' + id, { method: 'PUT', body: { ...body, status: editingStatus } });
    } else {
      await api('/announcements', { method: 'POST', body }); // new posts start as draft
    }
    closeModal();
    toast('ذخیره شد');
    await loadItems();
  } catch (err) {
    errEl.textContent = err.message;
    setHidden(errEl, false);
  }
});

// ---- boot ------------------------------------------------------------------

if (token()) {
  showMain();
  loadItems().catch((err) => toast(err.message));
} else {
  showLogin();
}
