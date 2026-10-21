// === API BASE ===
// Single constant for the community backend (Task 11). Dev points at the
// local Go server; Task 12 switches this to production.
const API_BASE = 'https://api.venedikgames.com';

// === YANDEX METRICA GOALS ===
(function() {
    if (typeof ym !== 'function') return;
    var M = 112546720;
    // Goal: any download button clicked (hero, CTA, nav, floating).
    // apk_download = total; apk_download_<pos> = per-button breakdown, so the
    // Conversions report shows each button's goal as its own row.
    document.addEventListener('click', function(e) {
        var el = e.target.closest('.btn-primary, .btn-outline, .nav-cta, .float-dl');
        if (!el) return;
        var pos = el.getAttribute('data-dl') || 'nav';
        ym(M, 'reachGoal', 'apk_download', { position: pos });
        ym(M, 'reachGoal', 'apk_download_' + pos, { position: pos });
    });
    // Goal: scrolled 75% of page
    var fired = false;
    window.addEventListener('scroll', function() {
        if (fired) return;
        var docH = document.documentElement.scrollHeight - window.innerHeight;
        if (docH > 0 && window.scrollY / docH >= 0.75) {
            fired = true;
            ym(M, 'reachGoal', 'scroll_75');
        }
    }, { passive: true });
})();

// === NAV SCROLL ===
var navbar = document.getElementById('navbar');
window.addEventListener('scroll', function() {
    navbar.classList.toggle('scrolled', window.scrollY > 40);
}, { passive: true });

// === MOBILE MENU ===
var hamburger = document.getElementById('hamburger');
var mobileMenu = document.getElementById('mobileMenu');
hamburger.addEventListener('click', function() { mobileMenu.classList.toggle('active'); });
mobileMenu.querySelectorAll('a').forEach(function(l) {
    l.addEventListener('click', function() { mobileMenu.classList.remove('active'); });
});

// === NAV SCROLL-SPY ===
(function() {
    // The login button carries href="#" but is not a section link; excluding
    // it (and guarding the lookup) keeps the scroll-spy from throwing on it.
    var links = document.querySelectorAll('.nav-links a[href^="#"]:not(#navLogin)');
    var sections = [];
    links.forEach(function(l) {
        try {
            var s = document.querySelector(l.getAttribute('href'));
            if (s) sections.push(s);
        } catch (e) { /* non-anchor href — not a section */ }
    });
    var spy = new IntersectionObserver(function(entries) {
        entries.forEach(function(e) {
            if (e.isIntersecting) {
                var id = '#' + e.target.id;
                links.forEach(function(l) {
                    l.classList.toggle('active', l.getAttribute('href') === id);
                });
            }
        });
    }, { rootMargin: '-40% 0px -50% 0px' });
    sections.forEach(function(s) { spy.observe(s); });
})();

// === SCROLL TO CONQUER ===
(function() {
    var fill = document.getElementById('conquerFill');
    var badge = document.getElementById('conquerBadge');
    if (!fill || !badge) return;
    var titles = ['⚔️ Scout', '🛡️ Commander', '⚔️ Warlord', '👑 Emperor'];
    var thresholds = [25, 50, 75, 100];
    window.addEventListener('scroll', function() {
        var docH = document.documentElement.scrollHeight - window.innerHeight;
        var pct = docH > 0 ? Math.round((window.scrollY / docH) * 100) : 0;
        fill.style.width = pct + '%';
        for (var i = thresholds.length - 1; i >= 0; i--) {
            if (pct >= thresholds[i]) {
                badge.textContent = titles[i];
                badge.classList.add('show');
                break;
            }
            if (i === 0) badge.classList.remove('show');
        }
    }, { passive: true });
})();

// === LIVE COUNTERS ===
(function() {
    var CIRC = 339.3; // 2πr, r=54 — matches the counter circle SVG
    document.querySelectorAll('.counter-number[data-target], .counter-number[data-random]').forEach(function(el) {
        var target = parseFloat(el.getAttribute('data-target'));
        var suffix = el.getAttribute('data-suffix') || '';
        var randomRange = el.getAttribute('data-random');
        var finalVal = target;
        var finalSuffix = suffix;
        var fg = null;
        var card = el.closest('.counter-card');
        if (card) fg = card.querySelector('.cc-fg');
        if (randomRange) {
            var parts = randomRange.split(',');
            var lo = parseInt(parts[0]);
            var hi = parseInt(parts[1]);
            finalVal = Math.floor(Math.random() * (hi - lo + 1)) + lo;
            finalSuffix = '';
        }
        var duration = 2000;
        var startTime = null;
        var started = false;

        function easeOut(t) { return 1 - Math.pow(1 - t, 3); }

        function animate(ts) {
            if (!startTime) startTime = ts;
            var elapsed = ts - startTime;
            var progress = Math.min(elapsed / duration, 1);
            var eased = easeOut(progress);
            var val = finalVal * eased;
            if (finalSuffix === 'M') el.textContent = val.toLocaleString('fa-IR', { maximumFractionDigits: 1 }) + ' میلیون';
            else if (finalSuffix === 'M+') el.textContent = '۱ میلیون+';
            else if (target === 4.7) el.textContent = val.toLocaleString('fa-IR', { maximumFractionDigits: 1 }) + ' میلیون';
            else el.textContent = Math.round(val).toLocaleString('fa-IR');
            // Ring fills to 80% in sync with the number.
            if (fg) fg.style.strokeDashoffset = String(CIRC * (1 - 0.8 * eased));
            if (progress < 1) requestAnimationFrame(animate);
            else {
                if (finalSuffix === 'M+') el.textContent = '۱ میلیون+';
                else if (target === 4.7) el.textContent = '۴٫۷ میلیون';
                else el.textContent = finalVal.toLocaleString('fa-IR');
            }
        }
        // Observe the war-strip plaque when present (all numbers animate
        // together as the plaque enters view), else the number itself.
        var obsTarget = el.closest('.war-strip') || el;
        var obs = new IntersectionObserver(function(entries) {
            entries.forEach(function(e) {
                if (e.isIntersecting && !started) {
                    started = true;
                    requestAnimationFrame(animate);
                }
            });
        }, { threshold: 0.2 });
        obs.observe(obsTarget);
    });
})();

// === EMBER PARTICLES ===
(function() {
    var c = document.getElementById('particles');
    if (!c || window.matchMedia('(prefers-reduced-motion:reduce)').matches) return;
    for (var i = 0; i < 40; i++) {
        var e = document.createElement('div');
        e.classList.add('ember');
        var s = Math.random() * 7 + 4;
        e.style.width = s + 'px';
        e.style.height = s + 'px';
        e.style.left = Math.random() * 100 + '%';
        e.style.bottom = Math.random() * 30 + '%';
        e.style.setProperty('--drift', (Math.random() - 0.5) * 140 + 'px');
        e.style.animationDuration = (Math.random() * 8 + 5) + 's';
        e.style.animationDelay = Math.random() * 8 + 's';
        if (Math.random() > 0.65) { e.style.background = 'var(--gold)'; e.style.boxShadow = '0 0 16px var(--gold-light)'; }
        c.appendChild(e);
    }
})();

// === VIDEO SOUND ===
(function() {
    var v = document.getElementById('featureVideo');
    var b = document.getElementById('soundToggle');
    var offI = document.getElementById('soundOffIcon');
    var onI = document.getElementById('soundOnIcon');
    if (!v || !b) return;
    var obs = new IntersectionObserver(function(e) {
        e.forEach(function(en) {
            if (en.isIntersecting) v.play().catch(function() {});
            else v.pause();
        });
    }, { threshold: 0.4 });
    obs.observe(v);
    b.addEventListener('click', function() {
        if (v.muted) {
            v.muted = false;
            offI.style.display = 'none';
            onI.style.display = 'block';
            b.classList.add('unmuted');
            b.title = 'صدا روشن است';
        } else {
            v.muted = true;
            onI.style.display = 'none';
            offI.style.display = 'block';
            b.classList.remove('unmuted');
            b.title = 'صدا خاموش است';
        }
    });
})();

// === SCROLL REVEAL ===
(function() {
    var els = document.querySelectorAll('.reveal');
    var obs = new IntersectionObserver(function(entries) {
        entries.forEach(function(e) {
            if (e.isIntersecting) {
                e.target.classList.add('visible');
                obs.unobserve(e.target);
            }
        });
    }, { threshold: 0.12, rootMargin: '0px 0px -40px 0px' });
    els.forEach(function(el) {
        obs.observe(el);
        var r = el.getBoundingClientRect();
        if (r.top < window.innerHeight * 0.88) { el.classList.add('visible'); obs.unobserve(el); }
    });
})();

// === PARALLAX ===
// Desktop-only: on mobile the hero container's centering uses
// transform:translateX(-50%), and a scroll-driven translateY would overwrite
// it and shove the image sideways.
(function() {
    var lottieEl = document.getElementById('heroLottie');
    if (!lottieEl) return;
    if (!window.matchMedia('(min-width:769px)').matches) return;
    window.addEventListener('scroll', function() {
        var sy = window.pageYOffset;
        if (sy > window.innerHeight) return;
        lottieEl.style.transform = 'translateY(' + (sy * 0.3) + 'px)';
    }, { passive: true });
})();

// === TESTIMONIALS SPLIDE ===
(function() {
    var list = document.getElementById('testimonialsList');
    if (!list || typeof Splide === 'undefined') return;
    var reviews = [
        { name: 'وحید', stars: 5, text: 'بازی خوبیه، سرگرم کننده هستش، جوایز خوبی میده و باعث تشویق شدن میشه بازی کنم' },
        { name: 'Amir', stars: 5, text: 'خیلی بازی خوبی بود. از هر نظر عالی بودم. از اسکین هاش، نیرو هاش و همه رویداد هاش راضی بودم. حتما دانلود کنید' },
        { name: 'Baran', stars: 4, text: 'بازی خوبیه معتادت میکنه. اگه بر میگشتم به عقب نسب نمی کردم!' },
        { name: 'تنها110', stars: 5, text: 'خیلی جذاب و قشنگه، مرسی از سازندش' },
        { name: 'امیر محمد', stars: 5, text: 'بهترین بازیه که تو بازار دیدم' },
        { name: 'مهنیا', stars: 5, text: 'بازیش خیلی عالیه، پیشنهاد می کنم نصب کنید. در کل عالیههه' },
        { name: 'رابان', stars: 5, text: 'بهترین بازی جهان! از کالاف و ماینکرافت همشون بهتره. سازنده عشقی' },
        { name: 'کاربر بی نام', stars: 5, text: 'عالی! اگه بری تو این بازی معتادش میشی' }
    ];
    reviews.forEach(function(r) {
        var li = document.createElement('li');
        li.className = 'splide__slide';
        var starsHtml = '';
        for (var s = 0; s < 5; s++) starsHtml += s < r.stars ? '★' : '☆';
        li.innerHTML = '<div class="testimonial-card"><div class="testimonial-stars">' + starsHtml + '</div><p class="testimonial-text">«' + r.text + '»</p><div class="testimonial-name">' + r.name + '</div></div>';
        list.appendChild(li);
    });
    var ts = new Splide('#testimonialsSplide', {
        type: 'loop', direction: 'rtl', perPage: 2, perMove: 1, gap: '1.5rem',
        autoplay: true, interval: 4000, pauseOnHover: true,
        arrows: false, pagination: true, speed: 600, drag: true,
        breakpoints: { 768: { perPage: 1 } }
    });
    ts.mount();
    (window.nbSplides = window.nbSplides || []).push(ts);
})();

// === GALLERY SPLIDE (3D Coverflow) ===
(function() {
    var list = document.getElementById('galleryList');
    if (!list || typeof Splide === 'undefined') return;
    var images = [
        'Gallery/1.webp', 'Gallery/2.webp', 'Gallery/3.webp',
        'Gallery/4.webp', 'Gallery/5.webp', 'Gallery/6.webp',
        'Gallery/7.webp', 'Gallery/8.webp', 'Gallery/9.webp'
    ];
    images.forEach(function(src, i) {
        var li = document.createElement('li');
        li.className = 'splide__slide';
        li.innerHTML = '<img src="' + src + '" alt="گیم پلی نبرد امپراتوری ' + (i + 1) + '" loading="lazy">';
        list.appendChild(li);
    });
    var gs = new Splide('#gallerySplide', {
        type: 'loop', direction: 'rtl', focus: 'center',
        perPage: 3, perMove: 1, gap: '0.5rem',
        autoplay: true, interval: 4000, pauseOnHover: false,
        arrows: true, pagination: true, speed: 700, drag: true,
        breakpoints: { 768: { perPage: 2, gap: '0.5rem' }, 480: { perPage: 1, gap: '0.25rem', arrows: false } }
    });
    var gsEl = document.getElementById('gallerySplide');
    gs.on('move', function() { if (gsEl) gsEl.classList.add('animating'); });
    gs.on('moved', function() { if (gsEl) gsEl.classList.remove('animating'); });
    gs.mount();
    (window.nbSplides = window.nbSplides || []).push(gs);
})();

// === TROOPS — Category tabs ===
(function() {
    var tabs = document.querySelectorAll('.troop-tab');
    var panels = document.querySelectorAll('.troop-panel');
    if (!tabs.length) return;
    tabs.forEach(function(t) {
        t.addEventListener('click', function() {
            var cat = t.getAttribute('data-cat');
            tabs.forEach(function(x) { x.classList.remove('active'); });
            t.classList.add('active');
            panels.forEach(function(p) {
                p.classList.toggle('active', p.getAttribute('data-panel') === cat);
            });
        });
    });
})();

// =====================================================================
// === NEWS MODULE (Task 11) ===========================================
// Consumes the community backend's public announcements API.
// Three entry points, detected by the presence of a container element:
//   index.html      → #newsGrid    (landing section: tabs + up to 6 cards)
//   news.html       → #newsAllGrid (full list with category tabs)
//   news-detail.html→ #newsDetail  (single post via ?id=)
// All API text is escaped before being injected into innerHTML (esc below).
// The list fetch is cached for 60s. On the landing page a failed fetch
// hides the whole section silently — no error surfaces to users.
// =====================================================================
(function() {
    var grid = document.getElementById('newsGrid');
    var allGrid = document.getElementById('newsAllGrid');
    var detailWrap = document.getElementById('newsDetail');
    if (!grid && !allGrid && !detailWrap) return;

    // esc makes API text safe to inject into innerHTML (same as admin app.js).
    function esc(s) {
        return String(s == null ? '' : s)
            .replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;')
            .replaceAll('"', '&quot;').replaceAll("'", '&#39;');
    }

    var CAT_FA = { notice: 'اطلاعیه', activity: 'رویداد' };
    var CACHE_TTL = 60000; // 60s list cache
    var cache = { at: 0, items: null, inflight: null };

    function normCat(c) { return c === 'activity' ? 'activity' : 'notice'; }

    function fmtDate(s) {
        if (!s) return '';
        try {
            var d = new Date(String(s).replace(' ', 'T') + 'Z');
            if (isNaN(d.getTime())) return String(s).slice(0, 10);
            return new Intl.DateTimeFormat('fa-IR', {
                year: 'numeric', month: 'long', day: 'numeric',
                calendar: 'persian', timeZone: 'UTC'
            }).format(d);
        } catch (e) {
            return String(s).slice(0, 10);
        }
    }

    function fetchList() {
        var now = Date.now();
        if (cache.items && now - cache.at < CACHE_TTL) return Promise.resolve(cache.items);
        if (cache.inflight) return cache.inflight;
        cache.inflight = fetch(API_BASE + '/api/announcements?limit=50')
            .then(function(r) { if (!r.ok) throw new Error('HTTP ' + r.status); return r.json(); })
            .then(function(d) {
                cache.items = (d && Array.isArray(d.items)) ? d.items : [];
                cache.at = Date.now();
                cache.inflight = null;
                return cache.items;
            })
            .catch(function(err) {
                cache.inflight = null;
                throw err;
            });
        return cache.inflight;
    }

    function cardHtml(a) {
        var title = (a.titleFa || '').trim() || (a.titleEn || '').trim() || '(بدون عنوان)';
        var summary = (a.summaryFa || '').trim() || (a.summaryEn || '').trim();
        var id = Number(a.id);
        if (!isFinite(id) || id <= 0) return '';
        var cat = normCat(a.category);
        return '<a class="news-card" href="news-detail.html?id=' + id + '">' +
            '<div class="news-card-top">' +
            '<span class="news-badge news-badge-' + cat + '">' + esc(CAT_FA[cat]) + '</span>' +
            '<span class="news-date">' + esc(fmtDate(a.publishedAt)) + '</span>' +
            '</div>' +
            '<h3 class="news-card-title">' + esc(title) + '</h3>' +
            (summary ? '<p class="news-card-summary">' + esc(summary) + '</p>' : '') +
            '</a>';
    }

    function filterBy(items, cat) {
        if (!cat) return items;
        return items.filter(function(a) { return normCat(a.category) === cat; });
    }

    // --- Landing page (index.html) ------------------------------------
    if (grid) {
        var section = document.getElementById('newsSection');
        var tabs = document.getElementById('newsTabs');
        var currentCat = '';

        function renderLanding() {
            var list = filterBy(cache.items || [], currentCat).slice(0, 6);
            grid.innerHTML = list.map(cardHtml).join('') ||
                '<p class="news-empty">به‌زودی خبرهای جدیدی منتشر می‌شود</p>';
        }

        if (tabs) {
            tabs.addEventListener('click', function(e) {
                var btn = e.target.closest('.news-tab');
                if (!btn) return;
                currentCat = btn.getAttribute('data-cat') || '';
                tabs.querySelectorAll('.news-tab').forEach(function(b) {
                    b.classList.toggle('active', b === btn);
                });
                renderLanding();
            });
        }

        fetchList()
            .then(renderLanding)
            .catch(function() {
                // Fail silently per spec: hide the section, never an error.
                if (section) section.style.display = 'none';
            });
    }

    // --- Full list page (news.html) -----------------------------------
    if (allGrid) {
        var allTabs = document.getElementById('newsTabs');
        var countEl = document.getElementById('newsCount');
        var allCat = '';

        function renderAll() {
            var list = filterBy(cache.items || [], allCat);
            allGrid.innerHTML = list.map(cardHtml).join('') ||
                '<p class="news-empty">خبری در این دسته منتشر نشده است</p>';
            if (countEl) countEl.textContent = list.length + ' خبر';
        }

        if (allTabs) {
            allTabs.addEventListener('click', function(e) {
                var btn = e.target.closest('.news-tab');
                if (!btn) return;
                allCat = btn.getAttribute('data-cat') || '';
                allTabs.querySelectorAll('.news-tab').forEach(function(b) {
                    b.classList.toggle('active', b === btn);
                });
                renderAll();
            });
        }

        fetchList()
            .then(renderAll)
            .catch(function() {
                allGrid.innerHTML = '<p class="news-empty">مشکلی در بارگذاری اخبار پیش آمد. لطفاً بعداً دوباره تلاش کنید.</p>';
            });
    }

    // --- Detail page (news-detail.html) --------------------------------
    if (detailWrap) {
        var notFoundHtml = '<div class="news-error">' +
            '<p style="margin-bottom:1.5rem">خبر مورد نظر پیدا نشد.</p>' +
            '<a href="news.html" class="btn btn-outline">بازگشت به اخبار</a></div>';

        var id = Number(new URLSearchParams(window.location.search).get('id'));
        if (!isFinite(id) || id <= 0) {
            detailWrap.innerHTML = notFoundHtml;
        } else {
            fetch(API_BASE + '/api/announcements/' + id)
                .then(function(r) { if (!r.ok) throw new Error('HTTP ' + r.status); return r.json(); })
                .then(function(a) {
                    var title = (a.titleFa || '').trim() || (a.titleEn || '').trim() || '(بدون عنوان)';
                    var content = (a.contentFa || '').trim() || (a.contentEn || '').trim() || '';
                    var cat = normCat(a.category);
                    var paras = content.split(/\r?\n/).map(function(p) { return p.trim(); })
                        .filter(function(p) { return p.length > 0; })
                        .map(function(p) { return '<p>' + esc(p) + '</p>'; })
                        .join('');
                    document.title = title + ' — نبرد امپراتوری';
                    detailWrap.innerHTML =
                        '<a class="news-back" href="news.html">' +
                        '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><line x1="5" y1="12" x2="19" y2="12"/><polyline points="12 5 19 12 12 19"/></svg>' +
                        '<span>بازگشت به اخبار</span></a>' +
                        '<div class="news-detail-card">' +
                        '<div class="news-detail-meta">' +
                        '<span class="news-badge news-badge-' + cat + '">' + esc(CAT_FA[cat]) + '</span>' +
                        '<span class="news-date">' + esc(fmtDate(a.publishedAt)) + '</span>' +
                        '</div>' +
                        '<h1 class="news-detail-title">' + esc(title) + '</h1>' +
                        (paras ? '<div class="news-detail-body">' + paras + '</div>' : '') +
                        '</div>';
                })
                .catch(function() { detailWrap.innerHTML = notFoundHtml; });
        }
    }
})();

// === LAZY APARAT EMBED ===
// The video player (~0.6MB of scripts) loads only when the features section
// approaches the viewport.
(function() {
    var frame = document.getElementById('73051857191');
    if (!frame) return;
    var loaded = false;
    var io = new IntersectionObserver(function(entries) {
        if (!entries[0].isIntersecting || loaded) return;
        loaded = true;
        io.disconnect();
        var s = document.createElement('script');
        s.type = 'text/JavaScript';
        s.async = true;
        s.src = frame.getAttribute('data-embed');
        frame.appendChild(s);
    }, { rootMargin: '400px' });
    io.observe(frame);
})();

// === HERO DOWNLOAD RING ===
// Circular badge over the hero image: fills the golden ring and counts up
// the install number once the hero is visible.
(function() {
    var ring = document.getElementById('heroDlRing');
    var fg = document.getElementById('ringFg');
    var num = document.getElementById('ringNum');
    if (!ring || !fg || !num) return;

    var TARGET = 4500000;
    var CIRC = 326.7; // 2πr, r=52 — matches the SVG circle

    function fmt(n) {
        if (n >= 1000000) {
            return (n / 1000000).toLocaleString('fa-IR', { maximumFractionDigits: 1 }) + ' میلیون';
        }
        return n.toLocaleString('fa-IR');
    }

    function finish() {
        num.textContent = fmt(TARGET);
        fg.style.strokeDashoffset = String(CIRC * 0.22);
    }

    function animate() {
        var t0 = null;
        var D = 2000;
        function easeOut(t) { return 1 - Math.pow(1 - t, 3); }
        function step(ts) {
            if (!t0) t0 = ts;
            var k = Math.min((ts - t0) / D, 1);
            var v = Math.round(TARGET * easeOut(k));
            num.textContent = fmt(v);
            fg.style.strokeDashoffset = String(CIRC * (1 - 0.78 * easeOut(k)));
            if (k < 1) requestAnimationFrame(step);
        }
        requestAnimationFrame(step);
    }

    if (window.matchMedia('(prefers-reduced-motion:reduce)').matches) { finish(); return; }
    var io = new IntersectionObserver(function(entries) {
        if (!entries[0].isIntersecting) return;
        io.disconnect();
        animate();
    }, { threshold: 0.3 });
    io.observe(ring);
})();

// === HERO IMAGE ROTATION ===
// Crossfades the hero slides. The first slide is a static <img> in the HTML
// (loads during parsing); the rest are added here and cycled every 7s.
// All screens use the 3:2 landscape set (hero-N.webp) — the container is 3:2
// everywhere, so the art shows fully with no crop.
(function() {
    var stage = document.getElementById('heroLottie');
    if (!stage) return;
    if (window.matchMedia('(prefers-reduced-motion:reduce)').matches) return;

    var imgs = [stage.querySelector('.hero-photo')].filter(Boolean);
    [2, 3, 4, 5].forEach(function(n) {
        var im = document.createElement('img');
        im.className = 'hero-photo';
        im.alt = '';
        im.src = 'hero-slides/hero-' + n + '.webp';
        stage.appendChild(im);
        imgs.push(im);
    });
    if (imgs.length < 2) return;

    var idx = 0;
    var rotate = function() {
        var next = (idx + 1) % imgs.length;
        imgs[idx].classList.remove('active');
        imgs[next].classList.add('active');
        idx = next;
    };
    // Decode every slide first so the crossfade never reveals a black gap
    // (undecoded images paint nothing while fading in).
    Promise.all(imgs.map(function(im) {
        if (im.decode) { return im.decode().catch(function() {}); }
        return new Promise(function(res) { if (im.complete) res(); else { im.onload = res; im.onerror = res; } });
    })).then(function() {
        setInterval(rotate, 7000);
    });
})();


// === HERO SELECT (mobile-first) ===
// Big hero standing on the altar above a regular avatar grid. Tap selects;
// the scene and section height stay stable, the current image is held while
// the next loads, and a load error swaps in an honest avatar medallion.
(function() {
    var grid = document.getElementById('roleList');
    var stageBox = document.getElementById('roleStageBox');
    var heroImg = document.getElementById('roleFullPic');
    var nameEl = document.getElementById('roleName');
    if (!grid || !stageBox || !heroImg || !nameEl) return;

    var roster = [
        { file: 'S-亚历山大', name: 'اسکندر', w: 36.2, lore: 'فرمانده مقدونی که جهان را فتح کرد.', skills: ['حمله برق آسا: سرعت ۳۰٪', 'فرمانده ذاتی: روحیه ۲۵٪', 'تسخیرناپذیر: دفاع ۴۰٪'] },
        { file: 'S-凯撒', name: 'سزار', w: 41.7, lore: 'فاتح گل ها و دیکتاتور رم.', skills: ['لژیون آهنین: پیاده نظام ۳۵٪', 'عبور از روبیکن: تصرف ۲۰٪', 'خطابه نبرد: روحیه ۲۰٪'] },
        { file: 'S-成吉思汗', name: 'چنگیز', w: 41.9, lore: 'بزرگ ترین فاتح تاریخ.', skills: ['سواران استپ: سواره نظام ۴۰٪', 'محاصره مغولی: تخریب ۳۰٪', 'کمان داران نخبه: برد ۲۵٪'] },
        { file: 'S-贞德', name: 'ژاندارک', w: 39.0, lore: 'دوشیزه اورلئان.', skills: ['الهام مقدس: بهبودی ۵۰٪', 'پرچمدار: روحیه ۳۰٪', 'دفاع مقدس: مقاومت ۴۵٪'] },
        { file: 'A-克丽奥佩特拉', name: 'کلئوپاترا', w: 28.1, lore: 'آخرین فرعون مصر.', skills: ['دیپلماسی: اتحاد ۳۵٪', 'ثروت نیل: منابع ۲۵٪', 'جاسوسان: اطلاعات ۲۰٪'] },
        { file: 'A-希帕蒂娅', name: 'هیپاتیا', w: 27.8, lore: 'فیلسوف اسکندریه.', skills: ['محاسبات: دقت ۳۰٪', 'ابداع: تحقیق ۲۵٪', 'استحکامات: مقاومت ۲۰٪'] },
        { file: 'A-狄奥多拉', name: 'تئودورا', w: 32.7, lore: 'امپراتریس بیزانس.', skills: ['دفاع: دیوارها ۳۵٪', 'اصلاحات: هزینه ۲۰٪', 'گارد: دفاع ۳۰٪'] },
        { file: 'A-巴托利', name: 'بارتولی', w: 35.1, lore: 'کنتس مجارستان.', skills: ['تاکتیک شب: غافلگیری ۴۰٪', 'قلعه: وحشت', 'استخدام: سرعت ۲۵٪'] },
        { file: 'A-克努特', name: 'کانوت', w: 40.0, lore: 'پادشاه وایکینگ ها.', skills: ['ناوگان: کشتی ۳۰٪', 'حمله: غارت ۳۵٪', 'اتحاد: متحدان ۲۰٪'] },
        { file: 'A-埃莉诺', name: 'النور', w: 30.8, lore: 'بانوی نبرد و فرمانده نگهبانان قلعه.', skills: ['شمشیر نور: حمله ۲۵٪', 'فرمان دفاع: دفاع ۲۰٪', 'روحیه سپاه: روحیه ۱۵٪'] },
        { file: 'A-埃里克', name: 'اریک', w: 27.6, lore: 'جنگجوی شمالی با تبر جنگی.', skills: ['خشم شمال: حمله ۳۰٪', 'سپر سنگی: دفاع ۲۰٪', 'غرش نبرد: روحیه ۱۵٪'] },
        { file: 'A-查理', name: 'چارلی', w: 33.4, lore: 'شوالیه جوان پادشاهی.', skills: ['سواره سبک: سرعت ۲۵٪', 'نیزه شاهانه: حمله ۲۰٪', 'تاخت و تاز: تعقیب ۱۵٪'] },
        { file: 'A-玛丽', name: 'ماری', w: 21.6, lore: 'کماندار زبده درباری.', skills: ['تیر دقیق: دقت ۳۰٪', 'باران تیر: سرعت ۲۰٪', 'چشم عقاب: برد ۲۵٪'] },
        { file: 'A-玛蒂尔达', name: 'ماتیلدا', w: 26.8, lore: 'فرمانده محاصره و ادوات جنگی.', skills: ['محاصره سنگین: تخریب ۳۵٪', 'منجنیق دوربرد: برد ۲۵٪', 'نفوذ دیوارها: تخریب ۲۰٪'] },
        { file: 'A-阿泰尔', name: 'آلتایر', w: 31.8, lore: 'شکارچی سایه ها و جاسوس اعظم.', skills: ['ضربه پنهان: غافلگیری ۴۰٪', 'نامرئی: استتار ۲۰٪', 'خنجر زهرآگین: زهر ۲۵٪'] },
        { file: 'B-爱丽丝', name: 'آلیس', w: 24.0, lore: 'کاشفی از دنیای دیگر.', skills: ['اکتشاف: شناسایی ۲۰٪', 'منطق: ضد کمین ۱۵٪', 'معجون: بهبودی ۱۰٪'] },
        { file: 'B-安东尼', name: 'آنتونی', w: 37.4, lore: 'ژنرال وفادار رم.', skills: ['حمله: قدرت ۲۰٪', 'وفاداری: فرار ۱۵٪', 'دوئل: قدرت ۲۵٪'] },
        { file: 'B-爱葛妮丝', name: 'اگنس', w: 41.6, lore: 'درمانگر میدان نبرد.', skills: ['شفای مقدس: بهبودی ۴۵٪', 'برکت سپاه: روحیه ۲۰٪', 'سپر نور: دفاع ۱۵٪'] },
        { file: 'B-艾伦', name: 'الن', w: 30.2, lore: 'کاشف مرزهای ناشناخته.', skills: ['نقشه برداری: شناسایی ۳۰٪', 'مسیر مخفی: سرعت ۲۰٪', 'کوله اکتشاف: منابع ۱۵٪'] }
    ];
    var btnList = [];
    var current = 0;
    var token = 0;
    var reduceMotion = window.matchMedia('(prefers-reduced-motion:reduce)').matches;

    // Build the avatar grid: equal squares, accessible buttons.
    roster.forEach(function(h, i) {
        var b = document.createElement('button');
        b.type = 'button';
        b.className = 'role_avatar';
        b.setAttribute('aria-label', 'نمایش ' + h.name);
        b.setAttribute('aria-selected', 'false');
        var im = document.createElement('img');
        im.src = 'Heroes-webp/Avatar/' + h.file + '.png';
        im.alt = '';
        im.loading = 'lazy';
        b.appendChild(im);
        b.addEventListener('click', function() { select(i); });
        grid.appendChild(b);
        btnList.push(b);
    });

    function select(i) {
        var t = ++token;
        if (i === current && btnList[i].getAttribute('aria-selected') === 'true') return;
        // Preload the next art; keep the current hero until it is ready.
        var next = new Image();
        next.src = 'Heroes-webp/' + roster[i].file + '.webp';
        next.onload = function() {
            if (t !== token) return; // a newer tap won
            swapTo(i, next.src);
        };
        next.onerror = function() {
            if (t !== token) return;
            // Honest fallback: the avatar as a medallion, never a broken state.
            heroImg.classList.add('role_hero_fallback');
            heroImg.src = 'Heroes-webp/Avatar/' + roster[i].file + '.png';
            heroImg.onload = null;
            applySelection(i);
            nameEl.textContent = roster[i].name;
        };
    }

    function swapTo(i, src) {
        heroImg.classList.remove('role_hero_fallback');
        if (!reduceMotion) heroImg.style.opacity = '0';
        setTimeout(function() {
            heroImg.src = src;
            applySelection(i);
            nameEl.textContent = roster[i].name;
            if (!reduceMotion) heroImg.style.opacity = '1';
        }, reduceMotion ? 0 : 200);
    }

    function applySelection(i) {
        current = i;
        heroImg.style.setProperty('--hw', roster[i].w + '%');
        btnList.forEach(function(b, k) {
            b.setAttribute('aria-selected', k === i ? 'true' : 'false');
        });
        updateStory(i);
    }

    function updateStory(i) {
        var h = roster[i];
        var bio = document.getElementById('heroBio');
        var skill = document.getElementById('heroSkill');
        var tactic = document.getElementById('heroTactic');
        if (bio) bio.innerHTML = '<strong>زندگی‌نامه و داستان:</strong> ' + h.lore;
        if (skill) skill.innerHTML = '<strong>مهارت ویژه:</strong> ' + h.skills[0];
        if (tactic) tactic.innerHTML = '<strong>تاکتیک نبرد:</strong> ' + (h.skills[1] || h.lore);
    }

    // Mobile accordion for the story panel
    var toggleBtn = document.getElementById('roleStoryToggle');
    var storyContent = document.getElementById('roleStoryContent');
    if (toggleBtn && storyContent) {
        toggleBtn.addEventListener('click', function() {
            storyContent.classList.toggle('open');
            toggleBtn.classList.toggle('active');
        });
    }

    // Auto-play: advance every 4.5s until the user touches an avatar.
    var autoTimer = setInterval(function() {
        if (!btnList.length) return;
        select((current + 1) % btnList.length);
    }, 4500);
    btnList.forEach(function(b) {
        b.addEventListener('click', function() { clearInterval(autoTimer); }, { once: true });
    });

    // Initial hero: eager load, then mark selected.
    heroImg.onload = function() { applySelection(0); nameEl.textContent = roster[0].name; heroImg.onload = null; };
    heroImg.src = 'Heroes-webp/' + roster[0].file + '.webp';
    heroImg.style.setProperty('--hw', roster[0].w + '%');
})();


// === STORY CAROUSEL (features) ===
// Instagram-Story style: scroll-snap cards sync the top progress segments
// via IntersectionObserver. No libraries.
(function() {
    var carousel = document.getElementById('storyCarousel');
    var cards = document.querySelectorAll('.story-card');
    var segs = document.querySelectorAll('.sp-seg');
    if (!carousel || !cards.length || !segs.length) return;

    var io = new IntersectionObserver(function(entries) {
        entries.forEach(function(e) {
            if (!e.isIntersecting) return;
            var idx = parseInt(e.target.getAttribute('data-step'), 10);
            segs.forEach(function(s, i) {
                s.classList.toggle('active', i === idx);
                s.classList.toggle('done', i < idx);
            });
        });
    }, { root: carousel, threshold: 0.6 });
    cards.forEach(function(c) { io.observe(c); });
})();

// === FLOATING DOWNLOAD BUTTON ===
// Appears once the visitor scrolls past the hero and hides while the bottom
// CTA section (which has its own button) is on screen.
(function() {
    var btn = document.getElementById('floatDl');
    if (!btn) return;
    var hero = document.getElementById('hero');
    var ctaSection = document.getElementById('download');
    var heroPast = false;
    var ctaVisible = false;

    function update() {
        btn.classList.toggle('show', heroPast && !ctaVisible);
    }
    window.addEventListener('scroll', function() {
        heroPast = hero ? window.scrollY > hero.offsetHeight - 80 : true;
        update();
    }, { passive: true });
    if (ctaSection && 'IntersectionObserver' in window) {
        var io = new IntersectionObserver(function(entries) {
            ctaVisible = entries[0].isIntersecting;
            update();
        }, { threshold: 0.15 });
        io.observe(ctaSection);
    }
    update();
})();

// === AUTH: EMAIL OTP LOGIN + PROFILE ===
(function() {
    var loginBtn = document.getElementById('navLogin');
    var mLogin = document.getElementById('mLogin');
    if (!loginBtn && !mLogin && !document.getElementById('profileBody')) return;

    var user = null;
    var overlay = null;
    var step = 1; // 1 = email, 2 = code
    var countdown = 0;
    var countdownTimer = null;

    // ---- shared styles (injected once, used by every page) ----
    var style = document.createElement('style');
    style.textContent =
        '.nav-login{color:var(--gold)!important;border:1px solid rgba(201,162,39,.45)!important;padding:.4rem 1.1rem!important;border-radius:8px!important;font-weight:700!important;transition:all .3s}' +
        '.nav-login:hover{border-color:var(--gold-light)!important;box-shadow:var(--glow-gold)!important}' +
        '.nav-login.logged-in{background:var(--gradient-gold)!important;color:var(--dark-bg)!important;border-color:transparent!important}' +
        '.auth-overlay{position:fixed;inset:0;background:rgba(13,10,7,.82);backdrop-filter:blur(8px);-webkit-backdrop-filter:blur(8px);z-index:1000;display:none;align-items:center;justify-content:center;padding:1rem}' +
        '.auth-overlay.open{display:flex}' +
        '.auth-card{position:relative;width:100%;max-width:400px;background:linear-gradient(160deg,#1c150e,#14100a);border:1px solid rgba(201,162,39,.3);border-radius:18px;padding:2.2rem 1.8rem;text-align:center;box-shadow:0 30px 80px rgba(0,0,0,.6),0 0 40px rgba(201,162,39,.12);animation:authIn .35s ease}' +
        '@keyframes authIn{from{opacity:0;transform:translateY(18px) scale(.97)}to{opacity:1;transform:none}}' +
        '.auth-close{position:absolute;top:.8rem;left:.8rem;background:none;border:none;color:var(--text-muted);font-size:1.6rem;cursor:pointer;line-height:1;padding:.2rem .5rem}' +
        '.auth-close:hover{color:var(--gold)}' +
        '.auth-card h3{font-family:var(--font-display);font-size:1.6rem;color:var(--gold);margin-bottom:.4rem}' +
        '.auth-sub{color:var(--text-muted);font-size:.85rem;margin-bottom:1.6rem;line-height:1.8}' +
        '.auth-card input{width:100%;padding:.9rem 1rem;border-radius:10px;border:1px solid rgba(245,230,200,.2);background:rgba(0,0,0,.35);color:var(--text-primary);font-family:var(--font-body);font-size:1rem;text-align:center;margin-bottom:1rem;outline:none;transition:border-color .3s,box-shadow .3s}' +
        '.auth-card input:focus{border-color:var(--gold);box-shadow:0 0 0 3px rgba(201,162,39,.15)}' +
        '.auth-card .btn{width:100%;justify-content:center}' +
        '.auth-resend{display:block;width:100%;margin-top:.8rem;background:none;border:none;color:var(--gold-light);font-family:var(--font-body);font-size:.85rem;cursor:pointer;text-decoration:underline;padding:.3rem}' +
        '.auth-resend:disabled{color:var(--text-muted);text-decoration:none;cursor:default}' +
        '.auth-error{color:#e8a3a3;font-size:.85rem;min-height:1.4em;margin-top:.9rem}' +
        '.auth-ok{color:#9bd8a5}' +
        '#authCode{letter-spacing:.6em;font-size:1.4rem;font-weight:700}' +
        '.profile-empty{max-width:420px;margin:0 auto;text-align:center;background:var(--glass-bg);border:1px solid var(--glass-border);border-radius:16px;padding:2.5rem 1.5rem}' +
        '.profile-empty p{color:var(--text-muted);margin-bottom:1.5rem;font-size:1.05rem}' +
        '.profile-card{max-width:460px;margin:0 auto;text-align:center;background:var(--glass-bg);border:1px solid rgba(201,162,39,.25);border-radius:20px;padding:2.5rem 1.5rem;box-shadow:0 24px 60px rgba(0,0,0,.45),0 0 30px rgba(201,162,39,.08)}' +
        '.profile-avatar{width:96px;height:96px;margin:0 auto 1.2rem;border-radius:50%;background:var(--gradient-gold);color:var(--dark-bg);display:flex;align-items:center;justify-content:center;font-family:var(--font-display);font-size:3rem;box-shadow:0 0 30px rgba(201,162,39,.35)}' +
        '.profile-name{font-family:var(--font-display);font-size:1.9rem;color:var(--gold);margin-bottom:.3rem}' +
        '.profile-email{color:var(--text-muted);font-size:.9rem;margin-bottom:1.8rem;direction:ltr}' +
        '.profile-stats{display:grid;grid-template-columns:1fr 1fr 1fr;gap:.9rem;margin-bottom:1.8rem}' +
        '.profile-stat{background:rgba(0,0,0,.3);border:1px solid var(--glass-border);border-radius:12px;padding:1rem .5rem}' +
        '.ps-value{display:block;font-family:var(--font-display);font-size:1.5rem;color:var(--gold-light);margin-bottom:.25rem}' +
        '.ps-label{font-size:.8rem;color:var(--text-muted)}';
    document.head.appendChild(style);

    // ---- API helper: always sends the session cookie ----
    function api(path, opts) {
        opts = opts || {};
        opts.credentials = 'include';
        if (opts.body && typeof opts.body === 'object') {
            opts.body = JSON.stringify(opts.body);
            opts.headers = Object.assign({ 'Content-Type': 'application/json' }, opts.headers || {});
        }
        return fetch(API_BASE + path, opts);
    }

    // ---- nav state ----
    function renderNav(u) {
        user = u;
        if (loginBtn) {
            if (u) {
                var name = (u.name || '').trim() || (u.email || '').split('@')[0];
                loginBtn.textContent = 'سلام، ' + name;
                loginBtn.href = 'profile.html';
                loginBtn.classList.add('logged-in');
            } else {
                loginBtn.textContent = 'ورود';
                loginBtn.href = '#';
                loginBtn.classList.remove('logged-in');
            }
        }
        if (mLogin) {
            mLogin.textContent = u ? 'پروفایل من' : 'ورود';
            mLogin.href = u ? 'profile.html' : '#';
        }
    }

    function checkSession() {
        api('/api/me')
            .then(function(r) {
                if (!r.ok) { renderNav(null); return null; }
                return r.json().then(renderNav);
            })
            .catch(function() { renderNav(null); });
    }

    // ---- login modal ----
    function buildOverlay() {
        overlay = document.createElement('div');
        overlay.className = 'auth-overlay';
        overlay.id = 'authOverlay';
        overlay.innerHTML =
            '<div class="auth-card">' +
            '<button class="auth-close" type="button" aria-label="بستن">×</button>' +
            '<h3>ورود به حساب</h3>' +
            '<p class="auth-sub">ایمیل خود را وارد کنید تا کد تأیید به صندوق ایمیل شما ارسال شود</p>' +
            '<form id="authForm1"><input type="email" id="authEmail" placeholder="ایمیل ثبت‌شده در بازی" dir="ltr" autocomplete="email" required>' +
            '<button class="btn btn-primary" type="submit">دریافت کد</button></form>' +
            '<form id="authForm2" style="display:none"><input id="authCode" placeholder="کد ۶ رقمی" dir="ltr" inputmode="numeric" maxlength="6" autocomplete="one-time-code" required>' +
            '<button class="btn btn-primary" type="submit">تأیید و ورود</button>' +
            '<button class="auth-resend" id="authResend" type="button">ارسال مجدد کد</button></form>' +
            '<p class="auth-error" id="authError"></p>' +
            '</div>';
        document.body.appendChild(overlay);
        overlay.addEventListener('click', function(e) { if (e.target === overlay) closeModal(); });
        overlay.querySelector('.auth-close').addEventListener('click', closeModal);

        var f1 = overlay.querySelector('#authForm1');
        var f2 = overlay.querySelector('#authForm2');
        var errEl = overlay.querySelector('#authError');
        var emailInput = overlay.querySelector('#authEmail');
        var codeInput = overlay.querySelector('#authCode');
        var resendBtn = overlay.querySelector('#authResend');

        function showError(msg, ok) {
            errEl.textContent = msg || '';
            errEl.className = 'auth-error' + (ok ? ' auth-ok' : '');
        }

        function startCountdown() {
            clearInterval(countdownTimer);
            countdown = 60;
            resendBtn.disabled = true;
            resendBtn.textContent = 'ارسال مجدد کد (۶۰ ثانیه)';
            countdownTimer = setInterval(function() {
                countdown--;
                if (countdown <= 0) {
                    clearInterval(countdownTimer);
                    resendBtn.disabled = false;
                    resendBtn.textContent = 'ارسال مجدد کد';
                } else {
                    resendBtn.textContent = 'ارسال مجدد کد (' + countdown + ' ثانیه)';
                }
            }, 1000);
        }

        function setBusy(form, busy) {
            var btn = form.querySelector('button[type=submit]');
            if (!btn) return;
            if (busy) {
                if (!btn.dataset.label) btn.dataset.label = btn.textContent;
                btn.textContent = 'در حال ارسال…';
                btn.disabled = true;
                btn.style.opacity = '.65';
            } else {
                if (btn.dataset.label) btn.textContent = btn.dataset.label;
                btn.disabled = false;
                btn.style.opacity = '';
            }
        }

        // apiWithTimeout: the api() helper plus a hard timeout so a dead
        // upstream (stale DNS, outage) surfaces as a fast error instead of a
        // silent hang.
        function apiWithTimeout(path, opts, ms) {
            var ctl = new AbortController();
            var timer = setTimeout(function() { ctl.abort(); }, ms || 20000);
            opts = opts || {};
            opts.signal = ctl.signal;
            return api(path, opts).finally(function() { clearTimeout(timer); });
        }

        function requestCode(email) {
            showError('');
            setBusy(f1, true);
            apiWithTimeout('/api/auth/otp/request', { method: 'POST', body: { email: email } })
                .then(function(r) { return r.json().then(function(b) { return { ok: r.ok, body: b }; }); })
                .then(function(res) {
                    setBusy(f1, false);
                    if (res.ok) {
                        step = 2;
                        f1.style.display = 'none';
                        f2.style.display = 'block';
                        codeInput.value = '';
                        codeInput.focus();
                        startCountdown();
                    } else {
                        showError(res.body && res.body.error ? res.body.error : 'خطا در ارسال کد؛ دوباره تلاش کنید');
                    }
                })
                .catch(function() {
                    setBusy(f1, false);
                    showError('مشکلی در اتصال پیش آمد؛ دوباره تلاش کنید');
                });
        }

        f1.addEventListener('submit', function(e) {
            e.preventDefault();
            requestCode(emailInput.value.trim());
        });

        f2.addEventListener('submit', function(e) {
            e.preventDefault();
            showError('');
            setBusy(f2, true);
            apiWithTimeout('/api/auth/otp/verify', { method: 'POST', body: { email: emailInput.value.trim(), code: codeInput.value.trim() } })
                .then(function(r) { return r.json().then(function(b) { return { ok: r.ok, body: b }; }); })
                .then(function(res) {
                    setBusy(f2, false);
                    if (!res.ok) {
                        showError(res.body && res.body.error ? res.body.error : 'کد اشتباه است');
                        return;
                    }
                    closeModal();
                    renderNav(res.body);
                    var onProfile = !!document.getElementById('profileBody');
                    if (onProfile) {
                        window.location.reload();
                    } else {
                        var toast = document.createElement('div');
                        toast.textContent = 'با موفقیت وارد شدید';
                        toast.style.cssText = 'position:fixed;bottom:2rem;right:50%;transform:translateX(50%);background:var(--gradient-gold);color:var(--dark-bg);padding:.8rem 1.8rem;border-radius:12px;font-weight:700;z-index:1100;box-shadow:0 12px 30px rgba(0,0,0,.5),var(--glow-gold)';
                        document.body.appendChild(toast);
                        setTimeout(function() { toast.remove(); }, 3000);
                    }
                })
                .catch(function() {
                    setBusy(f2, false);
                    showError('مشکلی در اتصال پیش آمد؛ دوباره تلاش کنید');
                });
        });

        resendBtn.addEventListener('click', function() {
            if (resendBtn.disabled) return;
            requestCode(emailInput.value.trim());
        });

        // Restrict the code input to digits.
        codeInput.addEventListener('input', function() {
            codeInput.value = codeInput.value.replace(/[^0-9]/g, '').slice(0, 6);
        });
    }

    function openModal() {
        if (!overlay) buildOverlay();
        step = 1;
        overlay.querySelector('#authForm1').style.display = 'block';
        overlay.querySelector('#authForm2').style.display = 'none';
        overlay.querySelector('#authError').textContent = '';
        overlay.classList.add('open');
        overlay.querySelector('#authEmail').focus();
    }

    function closeModal() {
        if (overlay) overlay.classList.remove('open');
        clearInterval(countdownTimer);
    }

    // Delegated binding: catches clicks on the nav and mobile-menu login
    // buttons no matter when the elements render, and survives any other
    // handler oddity. The direct listeners above are removed.
    document.addEventListener('click', function(e) {
        var t = e.target && e.target.closest ? e.target.closest('#navLogin, #mLogin') : null;
        if (!t) return;
        e.preventDefault();
        if (user) { window.location.href = 'profile.html'; return; }
        if (t.id === 'mLogin') {
            var menu = document.getElementById('mobileMenu');
            if (menu) menu.classList.remove('active');
        }
        openModal();
    });

    // ---- profile page ----
    var profileBody = document.getElementById('profileBody');
    if (profileBody) {
        var logoutBtn = document.getElementById('profileLogout');
        var profileActions = document.getElementById('profileActions');
        var loginWrap = document.getElementById('profileLoginWrap');

        function faNum(n) { return Number(n).toLocaleString('fa-IR'); }

        function escP(s) {
            return String(s).replace(/[&<>"']/g, function(c) {
                return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
            });
        }

        function renderProfile(u) {
            loginWrap.style.display = 'none';
            if (profileActions) profileActions.style.display = 'flex';
            var name = (u.name || '').trim() || 'فرمانده';
            var initial = name.charAt(0);
            profileBody.innerHTML =
                '<div class="profile-card">' +
                '<div class="profile-avatar">' + escP(initial) + '</div>' +
                '<h2 class="profile-name">' + escP(name) + '</h2>' +
                '<p class="profile-email">' + escP(u.email) + '</p>' +
                '<div class="profile-stats">' +
                '<div class="profile-stat"><span class="ps-value">' + faNum(u.castleLevel) + '</span><span class="ps-label">سطح قلعه</span></div>' +
                '<div class="profile-stat"><span class="ps-value">' + faNum(u.power) + '</span><span class="ps-label">قدرت</span></div>' +
                '<div class="profile-stat"><span class="ps-value">' + faNum(u.serverId) + '</span><span class="ps-label">سرور</span></div>' +
                '</div>' +
                '<a class="btn btn-primary" href="index.html#download">دانلود بازی</a>' +
                '</div>';
        }

        api('/api/me')
            .then(function(r) {
                if (!r.ok) {
                    loginWrap.style.display = 'block';
                    if (profileActions) profileActions.style.display = 'none';
                    return;
                }
                return r.json().then(function(u) {
                    renderProfile(u);
                    renderNav(u);
                });
            })
            .catch(function() {
                loginWrap.style.display = 'block';
                if (profileActions) profileActions.style.display = 'none';
            });

        if (logoutBtn) {
            logoutBtn.addEventListener('click', function() {
                api('/api/auth/logout', { method: 'POST' })
                    .then(function() { window.location.href = 'index.html'; })
                    .catch(function() { window.location.href = 'index.html'; });
            });
        }
    }

    checkSession();
})();

// === SPLIDE REFRESH ===
// Re-measure the sliders when the viewport changes (mobile URL-bar
// show/hide, rotation, refresh) so swipe and slide math stay correct.
(function() {
    var items = window.nbSplides || [];
    if (!items.length) return;
    var t = null;
    function refresh() {
        clearTimeout(t);
        t = setTimeout(function() {
            items.forEach(function(s) {
                if (s && typeof s.refresh === 'function') {
                    try { s.refresh(); } catch (e) {}
                }
            });
        }, 150);
    }
    window.addEventListener('resize', refresh, { passive: true });
    window.addEventListener('orientationchange', refresh, { passive: true });
    window.addEventListener('load', refresh, { passive: true });
    document.addEventListener('visibilitychange', function() {
        if (!document.hidden) refresh();
    });
})();
