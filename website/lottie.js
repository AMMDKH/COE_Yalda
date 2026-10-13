// === LOTTIE ROTATION ===
(function() {
    var container = document.getElementById('heroLottie');
    if (!container) return;
    if (window.matchMedia('(prefers-reduced-motion:reduce)').matches) {
        container.style.display = 'none'; return;
    }
    if (typeof JSZip === 'undefined' || typeof lottie === 'undefined') {
        container.style.display = 'none'; return;
    }
    var files = ['Lottie-compressed/Nabard.lottie', 'Lottie-compressed/Nabard_1.lottie', 'Lottie-compressed/Nabard 2.lottie', 'Lottie-compressed/Nabard 3.lottie', 'Lottie-compressed/Nabard 4.lottie', 'Lottie-compressed/Nabard5.lottie'];
    var idx = 0;
    var anim = null;
    var timer = null;
    var errorCount = 0;
    var ROTATE = 8000;
    // Mobile: single animation only — rotating through all 6 downloads ~9MB
    // over 48s on a 3G connection. Desktop keeps the full rotation.
    var isMobile = window.matchMedia('(max-width:768px)').matches;
    if (isMobile) { files = files.slice(0, 1); }

    // Mobile: show a static poster instantly so the hero never looks empty;
    // the animation swaps in once it is downloaded and decompressed.
    var poster = isMobile;
    if (poster) { container.style.background = "url('hero-poster.webp') center/cover no-repeat"; }

    function loadNext() {
        idx = (idx + 1) % files.length;
        load(files[idx]);
    }

    function load(src) {
        if (anim) { anim.destroy(); anim = null; }
        if (timer) clearTimeout(timer);

        fetch(src).then(function(resp) {
            return resp.arrayBuffer();
        }).then(function(buf) {
            return JSZip.loadAsync(buf);
        }).then(function(zip) {
            var jf = null;
            zip.forEach(function(p, f) { if (!f.dir && p.includes('animation') && p.endsWith('.json')) jf = f; });
            if (!jf) zip.forEach(function(p, f) { if (!f.dir && p.endsWith('.json') && !jf) jf = f; });
            if (!jf) { schedule(); return; }
            return jf.async('string').then(function(jsonStr) {
                var data = JSON.parse(jsonStr);
                // Inline images
                var promises = [];
                if (data.assets) {
                    for (var i = 0; i < data.assets.length; i++) {
                        (function(asset) {
                            if (asset.p && asset.u !== 'data:') {
                                var ip = asset.u ? (asset.u + asset.p) : asset.p;
                                var img = zip.file(ip) || zip.file('images/' + asset.p);
                                if (!img) { var seg = asset.p.split('/'); img = zip.file(seg[seg.length - 1]); }
                                if (img) {
                                    promises.push(img.async('base64').then(function(b64) {
                                        var ext = asset.p.split('.').pop().toLowerCase();
                                        var mime = ext === 'png' ? 'image/png' : ext === 'jpg' ? 'image/jpeg' : 'image/png';
                                        asset.p = 'data:' + mime + ';base64,' + b64;
                                        asset.u = 'data:';
                                    }));
                                }
                            }
                        })(data.assets[i]);
                    }
                }
                return Promise.all(promises).then(function() { return data; });
            });
        }).then(function(data) {
            if (!data) { schedule(); return; }
            errorCount = 0;
            if (poster) { container.style.background = ''; poster = false; }
            anim = lottie.loadAnimation({
                container: container, renderer: 'canvas', loop: true, autoplay: true,
                animationData: data,
                rendererSettings: { preserveAspectRatio: 'xMidYMid slice', clearCanvas: true }
            });
            requestAnimationFrame(function() {
                var cv = container.querySelector('canvas');
                if (cv) { cv.removeAttribute('width'); cv.removeAttribute('height'); cv.style.cssText = 'width:100%;height:100%;display:block'; }
                if (anim) anim.resize();
            });
            anim.addEventListener('error', function() {
                errorCount++;
                if (errorCount <= 3) return; // tolerate a few frame errors
                anim.destroy(); anim = null;
                loadNext();
            });
            schedule();
        }).catch(function(e) {
            console.warn('Lottie fail:', e.message);
            schedule();
        });
    }

    function schedule() {
        timer = setTimeout(loadNext, ROTATE);
    }

    load(files[0]);
})();
