/* yalda.js — vanilla ports for the static page.
   1. rolling counter           → countdown digits
   3. swipe-toast               → code-received toasts
   4. animated-list reveal      → codes list rows
*/
'use strict';

/* ════════════════════════════════════════════════════════
   1. Rolling counter — ported from React Bits <Counter /> (digits roll)
   ════════════════════════════════════════════════════════ */
const rcMod = (v, b) => ((v % b) + b) % b;
const rcWrap = o => rcMod(o + 5, 10) - 5;

function rollingCounter(container, opts = {}) {
  const minDigits = opts.minDigits ?? 2;
  const dur = opts.duration ?? 0.55;
  const digits = [];
  const ensure = n => {
    while (digits.length < n) {
      const d = document.createElement('span');
      d.className = 'rc-digit';
      d.style.setProperty('--rc-dur', dur + 's');
      const nums = [];
      for (let k = 0; k < 10; k++) {
        const num = document.createElement('span');
        num.className = 'rc-numeral';
        num.textContent = k;
        num.style.transform = `translateY(${(rcWrap(k) * 100).toFixed(2)}%)`;
        d.appendChild(num);
        nums.push(num);
      }
      container.appendChild(d);
      digits.push({ el: d, nums, pos: 0 });
    }
    while (digits.length > n) { digits.pop().el.remove(); }
  };
  return {
    set(value) {
      const str = String(Math.max(0, Math.floor(Number(value) || 0))).padStart(minDigits, '0');
      ensure(str.length);
      for (let i = 0; i < str.length; i++) {
        const target = Number(str[i]);
        const item = digits[i];
        const up = rcMod(target - item.pos, 10);
        const step = up > 5 ? up - 10 : up;
        item.pos += step;
        item.nums.forEach((num, k) => {
          num.style.transform = `translateY(${(rcWrap(k - item.pos) * 100).toFixed(2)}%)`;
        });
      }
    }
  };
}

/* ════════════════════════════════════════════════════════
   2. SwipeToast — ported from React Bits <SwipeToast />
   ════════════════════════════════════════════════════════ */
let toastStack = 0;
function swipeToast(opts = {}) {
  const title = opts.title ?? '';
  const description = opts.description ?? '';
  const duration = opts.duration ?? 3000;
  const actionLabel = opts.actionLabel ?? '';
  const onAction = opts.onAction;
  const onClose = opts.onClose;
  const reduce = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false;

  const el = document.createElement('div');
  el.className = 'swipe-toast';
  const idx = toastStack++;
  el.style.bottom = (76 + idx * 64) + 'px';
  el.innerHTML = `<div class="swipe-toast__card" role="status" aria-live="polite">
      <span class="swipe-toast__body">
        <span class="swipe-toast__title">${title}</span>
        ${description ? `<span class="swipe-toast__desc">${description}</span>` : ''}
      </span>
      ${actionLabel ? `<button type="button" class="swipe-toast__action">${actionLabel}</button>` : ''}
      <i class="swipe-toast__fuse"></i>
    </div>`;
  document.body.appendChild(el);

  const card = el.querySelector('.swipe-toast__card');
  const fuse = el.querySelector('.swipe-toast__fuse');
  let gone = false;
  let fuseTimer = null;

  const dismiss = reason => {
    if (gone) return;
    gone = true;
    toastStack = Math.max(0, toastStack - 1);
    clearTimeout(fuseTimer);
    el.classList.remove('in');
    el.classList.add('out');
    setTimeout(() => el.remove(), 380);
    onClose?.(reason);
  };

  requestAnimationFrame(() => el.classList.add('in'));

  if (duration > 0) {
    fuse.style.transition = `transform ${duration}ms linear`;
    requestAnimationFrame(() => { fuse.style.transform = 'scaleX(0)'; });
    fuseTimer = setTimeout(() => dismiss('timeout'), duration);
  }

  const btn = el.querySelector('.swipe-toast__action');
  if (btn) btn.onclick = () => { onAction?.(); dismiss('action'); };

  if (reduce) return { el, dismiss };

  let startY = 0, dy = 0, dragging = false, pid = null;
  card.addEventListener('pointerdown', e => {
    if (e.target.closest('button')) return;
    startY = e.clientY; dy = 0; dragging = true; pid = e.pointerId;
    try { card.setPointerCapture(e.pointerId); } catch (err) {}
  });
  card.addEventListener('pointermove', e => {
    if (!dragging || e.pointerId !== pid) return;
    dy = e.clientY - startY;
    if (dy > 0) card.style.transform = `translateY(${dy}px)`;
  });
  const up = e => {
    if (!dragging || e.pointerId !== pid) return;
    dragging = false;
    if (dy > 60) dismiss('swipe');
    else card.style.transform = '';
  };
  card.addEventListener('pointerup', up);
  card.addEventListener('pointercancel', up);

  return { el, dismiss };
}

/* ════════════════════════════════════════════════════════
   3. AnimatedList reveal — pop-in rows (adapted to the codes list)
   ════════════════════════════════════════════════════════ */
function revealRows(list) {
  const rows = list.querySelectorAll('.code-row');
  if (!rows.length || window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) return;
  rows.forEach((row, i) => {
    row.style.opacity = '0';
    row.style.transform = 'translateY(12px) scale(.92)';
    requestAnimationFrame(() => {
      row.style.transition = `transform 460ms cubic-bezier(.34,1.4,.64,1) ${i * 55}ms, opacity 300ms ease ${i * 55}ms`;
      row.style.opacity = '1';
      row.style.transform = 'none';
    });
    setTimeout(() => { row.style.transition = ''; }, i * 55 + 520);
  });
}

/* ════════════════════════════════════════════════════════
   Wiring — create the counters
   ════════════════════════════════════════════════════════ */
const countdownRollers = {
  days: rollingCounter(document.getElementById('cd-days')),
  hours: rollingCounter(document.getElementById('cd-hours')),
  mins: rollingCounter(document.getElementById('cd-mins'))
};

