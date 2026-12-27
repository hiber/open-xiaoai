(() => {
  window.addEventListener('error', (ev) => {
    try {
      const box = document.getElementById('login-screen');
      const errEl = document.getElementById('login-error');
      if (box && box.classList.contains('hidden') && document.getElementById('app-screen').classList.contains('hidden')) {
        box.classList.remove('hidden');
      }
      if (errEl && !errEl.textContent) {
        errEl.textContent = '页面脚本异常: ' + (ev.message || '请刷新重试');
      }
    } catch (_) {}
  });

  const state = {
    user: null,
    streamToken: '',
    wyBinding: null,
    authConfig: { netease_login: true, allow_netease_signup: true, invite_code_required: false },
    qrTimer: null,
    loginQrTimer: null,
    loginMode: 'wy',
    queue: [],
    queueIndex: -1,
    lyrics: [],
    lyricIndex: -1,
    showTlrc: true,
    lyricReqSeq: 0,
    activeTab: 'discover',
    speakerName: '小爱',
    entityStack: [],
    playlists: [],
    discoverCat: '全部',
  };

  const $ = (id) => document.getElementById(id);
  const audio = $('audio-el');

  if ('serviceWorker' in navigator) {
    navigator.serviceWorker.register('/sw.js').catch(() => {});
  }

  let toastTimer = null;
  function toast(msg) {
    const el = $('toast');
    el.textContent = msg;
    el.classList.remove('hidden');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.classList.add('hidden'), 2400);
  }

  function fmtCount(n) {
    if (!n) return '';
    if (n >= 100000000) return (n / 100000000).toFixed(1) + '亿';
    if (n >= 10000) return Math.round(n / 10000) + '万';
    return String(n);
  }

  function shuffleCopy(arr) {
    const out = arr.slice();
    for (let i = out.length - 1; i > 0; i--) {
      const j = Math.floor(Math.random() * (i + 1));
      [out[i], out[j]] = [out[j], out[i]];
    }
    return out;
  }

  async function api(path, opts) {
    opts = opts || {};
    const headers = Object.assign({ 'Content-Type': 'application/json' }, opts.headers || {});
    const fetchOpts = Object.assign({ credentials: 'same-origin' }, opts, { headers: headers });
    const res = await fetch(path, fetchOpts);
    const data = await res.json().catch(() => ({}));
    if (res.status === 401) {
      showLogin();
      throw new Error(data.error || '请先登录');
    }
    if (!res.ok) throw new Error(data.error || `请求失败 (${res.status})`);
    return data;
  }

  function stopLoginQRPoll() {
    if (state.loginQrTimer) {
      clearInterval(state.loginQrTimer);
      state.loginQrTimer = null;
    }
  }

  function showCookieFallback() {
    $('login-cookie-form').classList.remove('hidden');
  }

  async function startLoginQR() {
    stopLoginQRPoll();
    $('login-error').textContent = '';
    $('login-wy-qr-status').textContent = '正在生成二维码...';
    $('login-wy-qr-img').src = '';
    try {
      const res = await fetch('/api/v1/auth/netease/qr/create', { method: 'POST', credentials: 'same-origin' });
      const d = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(d.error || '生成二维码失败');
      $('login-wy-qr-img').src = d.qr_img;
      $('login-wy-qr-status').textContent = '等待扫码...';
      const key = d.key;
      let checking = false;
      const pollOnce = async () => {
        if (checking || !state.loginQrTimer) return;
        checking = true;
        try {
          const inv = encodeURIComponent(($('login-code-input').value || '').trim());
          const cr = await fetch(`/api/v1/auth/netease/qr/check?key=${encodeURIComponent(key)}&invite_code=${inv}&_t=${Date.now()}`, {
            credentials: 'same-origin',
            cache: 'no-store',
          });
          const c = await cr.json().catch(() => ({}));
          if (!cr.ok) {
            stopLoginQRPoll();
            $('login-wy-qr-status').textContent = '❌ ' + (c.error || '登录失败');
            $('login-error').textContent = c.error || '登录失败';
            showCookieFallback();
            return;
          }
          if (c.code === 800) {
            stopLoginQRPoll();
            $('login-wy-qr-status').textContent = '二维码已过期，请点击下方刷新';
          } else if (c.code === 801) {
            $('login-wy-qr-status').textContent = '等待扫码...';
          } else if (c.code === 802) {
            $('login-wy-qr-status').textContent = '已扫码，请在网易云音乐 App 上点击确认...';
          } else if (c.code === 803 && c.user) {
            stopLoginQRPoll();
            state.user = c.user;
            state.streamToken = c.stream_token || '';
            state.wyBinding = c.binding || null;
            toast(c.is_new_user ? '🎉 已通过网易云初始化账户，点击顶部昵称可设置小爱声纹' : '🎉 网易云扫码登录成功');
            showApp();
          } else {
            stopLoginQRPoll();
            const msg = c.message || `网易云返回异常状态 (code=${c.code})`;
            $('login-wy-qr-status').textContent = '⚠️ ' + msg;
            $('login-error').textContent = msg;
            showCookieFallback();
          }
        } catch (err) {
          $('login-wy-qr-status').textContent = '检查状态失败: ' + err.message;
          showCookieFallback();
        } finally {
          checking = false;
        }
      };
      state.loginQrTimer = setInterval(pollOnce, 2000);
      document.onvisibilitychange = () => {
        if (!document.hidden && state.loginQrTimer) pollOnce();
      };
    } catch (e) {
      $('login-wy-qr-status').textContent = '生成失败: ' + e.message;
      showCookieFallback();
    }
  }

  async function showLogin() {
    $('app-screen').classList.add('hidden');
    $('login-screen').classList.remove('hidden');
    $('login-cookie-form').classList.add('hidden');
    $('login-error').textContent = '';
    try {
      const res = await fetch('/api/v1/auth/config', { credentials: 'same-origin' });
      if (res.ok) state.authConfig = await res.json();
    } catch (_) {}
    const needGate = state.authConfig.invite_code_required && !state.authConfig.invite_gate_passed;
    $('login-wy-pane').classList.toggle('hidden', needGate);
    $('login-code-input').placeholder = needGate ? '请输入家庭邀请码（或管理员密码）后回车' : '管理员密码（回车登录）';
    if (needGate) {
      stopLoginQRPoll();
      return;
    }
    startLoginQR();
  }

  function renderUserBadge() {
    if (!state.user) return;
    const roleTag = state.user.role === 'admin' ? '管理员 · ' : '';
    const childTag = state.user.is_child ? '🧸 ' : '';
    const vp = state.user.voiceprint_name ? `声纹:${state.user.voiceprint_name}` : '点击设置';
    $('user-badge').textContent = `${childTag}${state.user.display_name}`;
    $('sidebar-user-name').textContent = `${childTag}${state.user.display_name}`;
    $('sidebar-user-sub').textContent = `${roleTag}${vp}`;
    $('btn-open-admin').classList.toggle('hidden', state.user.role !== 'admin');
  }

  function showApp() {
    stopLoginQRPoll();
    $('login-screen').classList.add('hidden');
    $('app-screen').classList.remove('hidden');
    renderUserBadge();
    renderSearchBrowse();
    loadNetEaseBinding();
    loadDiscover(state.discoverCat);
    loadHomeRecent();
    loadPlaylists();
    loadSpeakerStatus();
  }

  function esc(s) {
    return String(s || '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  }

  function streamURL(track) {
    const q = new URLSearchParams();
    if (track.track_key) q.set('track_key', track.track_key);
    if (track.source) q.set('source', track.source);
    if (track.source_id) q.set('source_id', track.source_id);
    if (track.name) q.set('name', track.name);
    if (track.singer) q.set('singer', track.singer);
    if (track.local_path) q.set('local_path', track.local_path);
    if (state.streamToken) q.set('tk', state.streamToken);
    return `/api/v1/stream?${q.toString()}`;
  }

  function normalizeCover(url) {
    const u = String(url || '').trim();
    if (!u) return '/icon.svg';
    if (location.protocol === 'https:' && u.indexOf('http://') === 0) {
      return 'https://' + u.slice(7);
    }
    return u;
  }

  function fmtTime(sec) {
    if (!sec || !isFinite(sec) || sec < 0) return '00:00';
    const m = Math.floor(sec / 60);
    const s = Math.floor(sec % 60);
    return (m < 10 ? '0' : '') + m + ':' + (s < 10 ? '0' : '') + s;
  }

  function updateMediaSession(t) {
    if (!t) return;
    document.title = t.name + (t.singer ? ' - ' + t.singer : '') + ' · 小爱家庭音乐';
    if (!('mediaSession' in navigator)) return;
    try {
      const cover = normalizeCover(t.pic_url);
      const art = cover !== '/icon.svg'
        ? [
            { src: cover, sizes: '300x300', type: 'image/jpeg' },
            { src: cover.replace('param=300y300', 'param=512y512'), sizes: '512x512', type: 'image/jpeg' },
          ]
        : [{ src: location.origin + '/icon.svg', sizes: '512x512', type: 'image/svg+xml' }];
      navigator.mediaSession.metadata = new MediaMetadata({
        title: t.name,
        artist: t.singer || '',
        album: t.album || '小爱家庭音乐',
        artwork: art,
      });
      navigator.mediaSession.setActionHandler('play', () => {
        const p = audio.play();
        if (p && p.catch) p.catch(() => {});
      });
      navigator.mediaSession.setActionHandler('pause', () => { audio.pause(); });
      navigator.mediaSession.setActionHandler('previoustrack', () => playLocalQueue(state.queue, (state.queueIndex - 1 + state.queue.length) % state.queue.length));
      navigator.mediaSession.setActionHandler('nexttrack', () => playLocalQueue(state.queue, (state.queueIndex + 1) % state.queue.length));
      navigator.mediaSession.setActionHandler('seekto', (details) => {
        if (details && typeof details.seekTime === 'number' && isFinite(details.seekTime)) {
          audio.currentTime = details.seekTime;
        }
      });
    } catch (_) {}
  }

  function parseLRC(lrcText, tlrcText) {
    const parseRaw = (txt) => {
      const out = [];
      const lines = String(txt || '').split(/\r?\n/);
      const re = /\[(\d{1,3}):(\d{1,2})(?:\.(\d{1,3}))?\]/g;
      for (let i = 0; i < lines.length; i++) {
        const line = lines[i];
        const times = [];
        let m;
        re.lastIndex = 0;
        while ((m = re.exec(line)) !== null) {
          const min = parseInt(m[1], 10);
          const sec = parseInt(m[2], 10);
          let ms = m[3] ? parseInt(m[3], 10) : 0;
          if (m[3] && m[3].length === 1) ms *= 100;
          else if (m[3] && m[3].length === 2) ms *= 10;
          times.push(min * 60 + sec + ms / 1000);
        }
        const text = line.replace(re, '').trim();
        if (!text || !times.length) continue;
        for (let j = 0; j < times.length; j++) {
          out.push({ time: times[j], text: text, trans: '' });
        }
      }
      out.sort((a, b) => a.time - b.time);
      return out;
    };
    const main = parseRaw(lrcText);
    const trans = parseRaw(tlrcText);
    if (main.length && trans.length) {
      for (let i = 0; i < main.length; i++) {
        for (let j = 0; j < trans.length; j++) {
          if (Math.abs(trans[j].time - main[i].time) < 0.6) {
            main[i].trans = trans[j].text;
            break;
          }
        }
      }
    }
    return main;
  }

  function renderLyricsBox() {
    const box = $('player-lyrics');
    box.innerHTML = '';
    if (!state.lyrics.length) {
      box.innerHTML = '<div class="muted small" style="padding:28px 0">暂无滚动歌词</div>';
      return;
    }
    let hasTrans = false;
    state.lyrics.forEach((ln, idx) => {
      if (ln.trans) hasTrans = true;
      const el = document.createElement('div');
      el.className = 'lyric-line' + (idx === state.lyricIndex ? ' active' : '');
      el.dataset.idx = String(idx);
      let html = `<div>${esc(ln.text)}</div>`;
      if (ln.trans && state.showTlrc) {
        html += `<div class="lyric-trans">${esc(ln.trans)}</div>`;
      }
      el.innerHTML = html;
      el.onclick = () => {
        if (isFinite(ln.time)) {
          audio.currentTime = ln.time;
          if (audio.paused) {
            const p = audio.play();
            if (p && p.catch) p.catch(() => {});
          }
        }
      };
      box.appendChild(el);
    });
    $('btn-toggle-tlrc').classList.toggle('hidden', !hasTrans);
    $('btn-toggle-tlrc').classList.toggle('primary', state.showTlrc);
  }

  function syncActiveLyric(curSec) {
    if (!state.lyrics.length) return;
    let idx = -1;
    for (let i = 0; i < state.lyrics.length; i++) {
      if (curSec >= state.lyrics[i].time - 0.15) idx = i;
      else break;
    }
    if (idx === state.lyricIndex) return;
    state.lyricIndex = idx;
    const box = $('player-lyrics');
    const nodes = box.querySelectorAll('.lyric-line');
    for (let i = 0; i < nodes.length; i++) {
      nodes[i].classList.toggle('active', i === idx);
    }
    if (idx >= 0 && nodes[idx]) {
      const target = nodes[idx].offsetTop - box.clientHeight / 2 + nodes[idx].clientHeight / 2;
      box.scrollTop = Math.max(0, target);
    }
  }

  function sourceLabel(src) {
    const s = String(src || '').toLowerCase();
    if (s === 'tx') return 'QQ音乐';
    if (s === 'kw') return '酷我';
    if (s === 'wy') return '网易云';
    return s ? s.toUpperCase() : '音乐';
  }

  function buildMetaLinksHTML(singer, album, source, artistId, albumId) {
    const parts = [];
    const src = String(source || '').toLowerCase();
    const srcAttr = src ? ` data-source="${esc(src)}"` : '';
    const s = String(singer || '').trim();
    if (s && s !== '未知歌手') {
      const artists = s.split(/\s*[\/、]\s*/).filter(Boolean);
      const singleArtId = (artists.length === 1 && artistId) ? ` data-artist-id="${esc(artistId)}"` : '';
      const artHtml = artists.map((a) => `<span class="meta-link" data-artist="${esc(a)}"${singleArtId}${srcAttr}>${esc(a)}</span>`).join(' / ');
      parts.push(artHtml);
    } else {
      parts.push('未知歌手');
    }
    const al = String(album || '').trim();
    if (al) {
      const alIdAttr = albumId ? ` data-album-id="${esc(albumId)}"` : '';
      parts.push(`<span class="meta-link" data-album="${esc(al)}" data-singer="${esc(s)}"${alIdAttr}${srcAttr}>${esc(al)}</span>`);
    }
    return parts.join(' · ');
  }

  function bindMetaLinks(root, closePlayer) {
    if (!root) return;
    const links = root.querySelectorAll('.meta-link');
    for (let i = 0; i < links.length; i++) {
      links[i].onclick = (ev) => {
        ev.stopPropagation();
        if (closePlayer) $('player-modal').classList.add('hidden');
        const el = links[i];
        const src = el.dataset.source || '';
        if (el.dataset.artist) {
          openArtistPage(el.dataset.artistId || '', el.dataset.artist, src);
        } else if (el.dataset.album) {
          openAlbumPage(el.dataset.albumId || '', el.dataset.album, el.dataset.singer || '', src);
        }
      };
    }
  }

  function clearEntityView() {
    state.entityStack = [];
    const view = $('entity-view');
    if (view) {
      view.classList.add('hidden');
      view.innerHTML = '';
    }
  }

  function popEntityView() {
    state.entityStack.pop();
    if (!state.entityStack.length) {
      clearEntityView();
      const panel = $(`tab-${state.activeTab}`);
      if (panel) panel.classList.remove('hidden');
      const titles = { discover: '主页', playlists: '资料库', search: '搜索', speaker: state.speakerName || '小爱' };
      $('page-title').textContent = titles[state.activeTab] || '家庭音乐';
      return;
    }
    const prev = state.entityStack[state.entityStack.length - 1];
    renderEntityEntry(prev);
  }

  function pushEntityEntry(entry) {
    state.entityStack.push(entry);
    document.querySelectorAll('.tab-panel').forEach((p) => p.classList.add('hidden'));
    $('entity-view').classList.remove('hidden');
    window.scrollTo(0, 0);
    renderEntityEntry(entry);
  }

  function openArtistPage(id, name, source) {
    if (!id && !name) return;
    pushEntityEntry({ type: 'artist', id: String(id || ''), name: String(name || ''), source: String(source || '') });
  }

  function openAlbumPage(id, name, singer, source) {
    if (!id && !name) return;
    pushEntityEntry({ type: 'album', id: String(id || ''), name: String(name || ''), singer: String(singer || ''), source: String(source || '') });
  }

  async function renderEntityEntry(entry) {
    const view = $('entity-view');
    const backText = state.entityStack.length > 1 ? '← 上一页' : '← 返回';
    $('page-title').textContent = entry.name || (entry.type === 'artist' ? '歌手' : '专辑');
    view.innerHTML = `<div class="section-head"><button type="button" class="btn small" id="btn-entity-back">${backText}</button></div><div class="card muted small">正在加载${entry.type === 'artist' ? '作者/歌手' : '专辑'}信息...</div>`;
    $('btn-entity-back').onclick = popEntityView;

    try {
      if (entry.type === 'artist') {
        const q = new URLSearchParams();
        if (entry.source) q.set('source', entry.source);
        if (entry.id) q.set('id', entry.id);
        if (entry.name) q.set('name', entry.name);
        const d = await api('/api/v1/artist?' + q.toString());
        const art = d.artist || {};
        const artSrc = art.source || entry.source || 'wy';
        const albums = d.albums || [];
        const tracks = d.tracks || [];
        $('page-title').textContent = art.name || entry.name || '歌手';
        view.innerHTML = '';

        const head = document.createElement('div');
        head.className = 'section-head';
        head.innerHTML = `<button type="button" class="btn small" id="btn-entity-back">${backText}</button><span class="muted small"><span class="badge">${esc(sourceLabel(artSrc))}</span> 热门 ${tracks.length} 首 · 专辑 ${albums.length} 张</span>`;
        view.appendChild(head);
        $('btn-entity-back').onclick = popEntityView;

        const hero = document.createElement('div');
        hero.className = 'detail-hero';
        hero.innerHTML = `
          <img class="detail-cover artist-avatar" src="${esc(normalizeCover(art.avatar_url))}" alt="" />
          <div class="detail-info">
            <div class="detail-title">${esc(art.name || entry.name)}</div>
            <div class="muted small">${esc((art.brief_desc || (sourceLabel(artSrc) + ' 作者/歌手')).slice(0, 80))}</div>
          </div>
        `;
        view.appendChild(hero);

        if (albums.length) {
          const hAl = document.createElement('div');
          hAl.className = 'section-head';
          hAl.innerHTML = `<h2>专辑 (${albums.length})</h2>`;
          view.appendChild(hAl);
          const alScroll = document.createElement('div');
          alScroll.className = 'h-scroll';
          albums.forEach((al) => {
            const card = document.createElement('div');
            card.className = 'chart-card';
            const pill = al.publish_year ? `${al.publish_year}${al.size ? ' · ' + al.size + '首' : ''}` : (al.size ? `${al.size}首` : '');
            card.innerHTML = `
              <div class="cover-wrap">
                <img src="${esc(normalizeCover(al.cover_url))}" loading="lazy" alt="" />
                ${pill ? `<span class="cover-pill">${esc(pill)}</span>` : ''}
              </div>
              <div class="card-title">${esc(al.name)}</div>
            `;
            card.onclick = () => openAlbumPage(al.id, al.name, art.name || entry.name, al.source || artSrc);
            alScroll.appendChild(card);
          });
          view.appendChild(alScroll);
        }

        const hSongs = document.createElement('div');
        hSongs.className = 'section-head';
        hSongs.style.marginTop = '14px';
        hSongs.innerHTML = `<h2>热门作品 (${tracks.length})</h2>`;
        view.appendChild(hSongs);
        if (tracks.length) view.appendChild(makePlayAllBar(tracks, `好的，播放${art.name || entry.name}的作品`));
        const listBox = document.createElement('div');
        view.appendChild(listBox);
        renderTracks(listBox, tracks);
      } else {
        const q = new URLSearchParams();
        if (entry.source) q.set('source', entry.source);
        if (entry.id) q.set('id', entry.id);
        if (entry.name) q.set('name', entry.name);
        if (entry.singer) q.set('singer', entry.singer);
        const d = await api('/api/v1/album?' + q.toString());
        const al = d.album || {};
        const alSrc = al.source || entry.source || 'wy';
        const tracks = d.tracks || [];
        $('page-title').textContent = al.name || entry.name || '专辑';
        view.innerHTML = '';

        const head = document.createElement('div');
        head.className = 'section-head';
        head.innerHTML = `<button type="button" class="btn small" id="btn-entity-back">${backText}</button><span class="muted small"><span class="badge">${esc(sourceLabel(alSrc))}</span> 共 ${tracks.length} 集/首${al.publish_year ? ' · ' + al.publish_year : ''}</span>`;
        view.appendChild(head);
        $('btn-entity-back').onclick = popEntityView;

        const artistLink = al.artist_name
          ? `<span class="meta-link" data-artist="${esc(al.artist_name)}" data-artist-id="${esc(al.artist_id || '')}" data-source="${esc(alSrc)}">${esc(al.artist_name)}</span>`
          : '';
        const hero = document.createElement('div');
        hero.className = 'detail-hero';
        hero.innerHTML = `
          <img class="detail-cover" src="${esc(normalizeCover(al.cover_url))}" alt="" />
          <div class="detail-info">
            <div class="detail-title">${esc(al.name || entry.name)}</div>
            <div class="muted small">${artistLink}${al.publish_year ? ' · ' + esc(al.publish_year) : ''}</div>
            ${al.description ? `<div class="muted small" style="margin-top:4px">${esc(al.description.slice(0, 75))}</div>` : ''}
          </div>
        `;
        bindMetaLinks(hero, false);
        view.appendChild(hero);

        if (tracks.length) view.appendChild(makePlayAllBar(tracks, `好的，播放专辑${al.name || entry.name}`));
        const listBox = document.createElement('div');
        view.appendChild(listBox);
        renderTracks(listBox, tracks);
      }
    } catch (e) {
      view.innerHTML = `<div class="section-head"><button type="button" class="btn small" id="btn-entity-back">${backText}</button></div><div class="card error-text">${esc(e.message)}</div>`;
      $('btn-entity-back').onclick = popEntityView;
    }
  }

  function applyTrackVisuals(t) {
    const cover = normalizeCover(t.pic_url);
    $('mini-cover').src = cover;
    $('player-cover').src = cover;
    $('player-song-name').textContent = t.name || '未播放';
    const subEl = $('player-song-sub');
    subEl.innerHTML = buildMetaLinksHTML(t.singer, t.album, t.source, t.artist_id, t.album_id);
    bindMetaLinks(subEl, true);
    updateMediaSession(t);
  }

  async function loadTrackLyricsAndCover(t) {
    const seq = ++state.lyricReqSeq;
    state.lyrics = [];
    state.lyricIndex = -1;
    $('btn-toggle-tlrc').classList.add('hidden');
    $('player-lyrics').innerHTML = '<div class="muted small" style="padding:28px 0">加载歌词中...</div>';
    try {
      const q = new URLSearchParams();
      if (t.track_key) q.set('track_key', t.track_key);
      if (t.source) q.set('source', t.source);
      if (t.source_id) q.set('source_id', t.source_id);
      if (t.name) q.set('name', t.name);
      if (t.singer) q.set('singer', t.singer);
      if (t.local_path) q.set('local_path', t.local_path);
      const d = await api('/api/v1/lyric?' + q.toString());
      if (seq !== state.lyricReqSeq) return;
      if (d.pic_url && !t.pic_url) {
        t.pic_url = d.pic_url;
        applyTrackVisuals(t);
      }
      state.lyrics = parseLRC(d.lrc || '', d.tlrc || '');
      renderLyricsBox();
      syncActiveLyric(audio.currentTime || 0);
    } catch (_) {
      if (seq === state.lyricReqSeq) {
        $('player-lyrics').innerHTML = '<div class="muted small" style="padding:28px 0">暂无歌词</div>';
      }
    }
  }

  function playLocalQueue(tracks, index) {
    if (!tracks || !tracks.length) return;
    state.queue = tracks.slice();
    state.queueIndex = Math.max(0, Math.min(index, state.queue.length - 1));
    const t = state.queue[state.queueIndex];
    $('mini-player').classList.remove('hidden');
    $('mini-title').textContent = t.name;
    $('mini-sub').textContent = `${t.singer || '未知歌手'} · ${state.queueIndex + 1}/${state.queue.length}`;
    applyTrackVisuals(t);
    $('player-seek').value = 0;
    $('player-cur-time').textContent = '00:00';
    $('player-dur-time').textContent = t.duration_ms ? fmtTime(t.duration_ms / 1000) : '00:00';
    try { if (!audio.paused) audio.pause(); } catch (_) {}
    audio.src = streamURL(t);
    const playPromise = audio.play();
    if (playPromise && typeof playPromise.catch === 'function') {
      playPromise.catch((e) => toast('播放启动失败: ' + e.message));
    }
    $('mini-toggle').textContent = '⏸';
    $('pl-toggle').textContent = '⏸';
    highlightPlayingTracks();
    loadTrackLyricsAndCover(t);
  }

  function highlightPlayingTracks() {
    const cur = (state.queueIndex >= 0 && state.queue[state.queueIndex]) ? state.queue[state.queueIndex] : null;
    const curKey = cur ? (cur.track_key || (cur.source + ':' + cur.source_id + ':' + cur.name)) : '';
    const rows = document.querySelectorAll('.track-row[data-tkey]');
    for (let i = 0; i < rows.length; i++) {
      rows[i].classList.toggle('playing', !!curKey && rows[i].dataset.tkey === curKey);
    }
  }

  audio.addEventListener('ended', () => {
    if (state.queue.length > 1) {
      playLocalQueue(state.queue, (state.queueIndex + 1) % state.queue.length);
    }
  });
  audio.addEventListener('pause', () => { $('mini-toggle').textContent = '▶️'; $('pl-toggle').textContent = '▶️'; });
  audio.addEventListener('play', () => { $('mini-toggle').textContent = '⏸'; $('pl-toggle').textContent = '⏸'; });
  audio.addEventListener('timeupdate', () => {
    const cur = audio.currentTime || 0;
    const dur = audio.duration || 0;
    $('player-cur-time').textContent = fmtTime(cur);
    if (dur && isFinite(dur)) {
      $('player-dur-time').textContent = fmtTime(dur);
      $('player-seek').max = dur;
      $('player-seek').value = cur;
      const fill = $('mini-progress-fill');
      if (fill) fill.style.width = Math.min(100, Math.max(0, (cur / dur) * 100)) + '%';
      if ('mediaSession' in navigator && typeof navigator.mediaSession.setPositionState === 'function') {
        try {
          navigator.mediaSession.setPositionState({ duration: dur, playbackRate: audio.playbackRate || 1, position: cur });
        } catch (_) {}
      }
    }
    syncActiveLyric(cur);
  });

  const openPlayerModal = () => {
    if (state.queueIndex >= 0 && state.queue[state.queueIndex]) {
      $('player-modal').classList.remove('hidden');
      syncActiveLyric(audio.currentTime || 0);
    }
  };
  $('mini-cover').onclick = openPlayerModal;
  $('mini-info').onclick = openPlayerModal;
  $('btn-close-player').onclick = () => $('player-modal').classList.add('hidden');
  $('btn-toggle-tlrc').onclick = () => {
    state.showTlrc = !state.showTlrc;
    renderLyricsBox();
  };
  $('player-seek').oninput = () => {
    const v = parseFloat($('player-seek').value);
    if (isFinite(v)) audio.currentTime = v;
  };

  const togglePlayPause = () => {
    if (audio.paused) {
      const p = audio.play();
      if (p && p.catch) p.catch(() => {});
    } else {
      audio.pause();
    }
  };
  const playPrev = () => {
    if (state.queue.length) playLocalQueue(state.queue, (state.queueIndex - 1 + state.queue.length) % state.queue.length);
  };
  const playNext = () => {
    if (state.queue.length) playLocalQueue(state.queue, (state.queueIndex + 1) % state.queue.length);
  };
  const castCurrent = () => {
    if (state.queue.length) castToSpeaker(state.queue, state.queueIndex, '');
  };

  $('mini-toggle').onclick = togglePlayPause;
  $('mini-prev').onclick = playPrev;
  $('mini-next').onclick = playNext;
  $('mini-cast').onclick = castCurrent;
  $('pl-toggle').onclick = togglePlayPause;
  $('pl-prev').onclick = playPrev;
  $('pl-next').onclick = playNext;
  $('pl-cast').onclick = castCurrent;
  $('pl-fav').onclick = () => {
    if (state.queueIndex >= 0 && state.queue[state.queueIndex]) {
      addFavorite(state.queue[state.queueIndex]);
    }
  };

  async function castToSpeaker(tracks, startIndex, announce) {
    if (!tracks || !tracks.length) return toast('列表为空');
    try {
      await api('/api/v1/speaker/play', {
        method: 'POST',
        body: JSON.stringify({ tracks, start_index: startIndex, announce }),
      });
      toast(`已推送 ${tracks.length} 首到小爱音箱`);
    } catch (e) {
      toast(e.message);
    }
  }

  async function addFavorite(track) {
    try {
      const d = await api('/api/v1/favorites', { method: 'POST', body: JSON.stringify(track) });
      toast(d.cloud_synced ? `❤️ 已收藏并同步到网易云：${track.name}` : `❤️ 已收藏：${track.name}`);
    } catch (e) {
      toast(e.message);
    }
  }

  function makePlayAllBar(tracks, announce, extraButtons = []) {
    const bar = document.createElement('div');
    bar.className = 'play-all-bar';
    const bPlay = document.createElement('button');
    bPlay.className = 'btn small primary';
    bPlay.textContent = `▶️ 播放全部 (${tracks.length})`;
    bPlay.onclick = () => playLocalQueue(tracks, 0);

    const bShuffle = document.createElement('button');
    bShuffle.className = 'btn small';
    bShuffle.textContent = '🔀 随机';
    bShuffle.onclick = () => playLocalQueue(shuffleCopy(tracks), 0);

    const bCast = document.createElement('button');
    bCast.className = 'btn small';
    bCast.textContent = '🔊 小爱播全部';
    bCast.onclick = () => castToSpeaker(tracks, 0, announce || '');

    bar.append(bPlay, bShuffle, bCast, ...extraButtons);
    return bar;
  }

  function renderTracks(container, tracks, opts) {
    opts = opts || {};
    container.innerHTML = '';
    if (!tracks || !tracks.length) {
      container.classList.remove('track-list');
      container.innerHTML = '<div class="card muted small">暂无歌曲</div>';
      return;
    }
    container.classList.add('track-list');
    tracks.forEach((t, idx) => {
      const row = document.createElement('div');
      row.className = 'track-row';
      row.dataset.tkey = t.track_key || (t.source + ':' + t.source_id + ':' + t.name);
      const cover = normalizeCover(t.pic_url);
      row.innerHTML = `
        <img class="track-cover" src="${esc(cover)}" loading="lazy" alt="" />
        <div class="track-meta">
          <div class="track-name">${esc(t.name)}</div>
          <div class="track-sub">${buildMetaLinksHTML(t.singer, t.album, t.source, t.artist_id, t.album_id)} <span class="badge">${esc(t.source || 'lx')}</span></div>
        </div>
        <div class="track-actions">
          <button class="icon-btn primary" data-act="play" title="从此处播放列表">▶️</button>
          <button class="icon-btn" data-act="cast" title="推到小爱">🔊</button>
          ${opts.removeFav ? '<button class="icon-btn" data-act="unfav" title="取消收藏">💔</button>' : '<button class="icon-btn" data-act="fav" title="收藏">❤️</button>'}
        </div>
      `;
      bindMetaLinks(row, false);
      row.querySelector('.track-cover').onclick = () => playLocalQueue(tracks, idx);
      row.querySelector('.track-meta').onclick = () => playLocalQueue(tracks, idx);
      row.querySelector('[data-act="play"]').onclick = () => playLocalQueue(tracks, idx);
      row.querySelector('[data-act="cast"]').onclick = () => castToSpeaker(tracks, idx, '');
      const favBtn = row.querySelector('[data-act="fav"]');
      if (favBtn) favBtn.onclick = () => addFavorite(t);
      const unfavBtn = row.querySelector('[data-act="unfav"]');
      if (unfavBtn) unfavBtn.onclick = async () => {
        await api(`/api/v1/favorites?track_key=${encodeURIComponent(t.track_key)}`, { method: 'DELETE' });
        toast('已取消收藏');
        openFavorites();
      };
      container.appendChild(row);
    });
    highlightPlayingTracks();
  }

  // --- Discover (Apple Music Home) ---
  function showDiscoverHome() {
    $('discover-detail').classList.add('hidden');
    $('discover-home').classList.remove('hidden');
  }

  async function loadHomeRecent() {
    const wrap = $('home-recent-wrap');
    const box = $('home-recent');
    try {
      const d = await api('/api/v1/history');
      const items = (d.items || []).slice(0, 10);
      if (!items.length) {
        wrap.classList.add('hidden');
        return;
      }
      wrap.classList.remove('hidden');
      box.innerHTML = '';
      const tracks = items.map((i) => i.track);
      items.forEach((it, idx) => {
        const t = it.track;
        const card = document.createElement('div');
        card.className = 'chart-card';
        card.innerHTML = `
          <div class="cover-wrap">
            <img src="${esc(normalizeCover(t.pic_url))}" loading="lazy" alt="" />
          </div>
          <div class="card-title">${esc(t.name)}</div>
        `;
        card.onclick = () => playLocalQueue(tracks, idx);
        box.appendChild(card);
      });
    } catch (_) {
      wrap.classList.add('hidden');
    }
  }
  $('btn-home-see-history').onclick = () => {
    switchTab('playlists');
    openHistory(false);
  };

  async function loadDiscover(cat) {
    state.discoverCat = cat || '全部';
    const chartsEl = $('discover-charts');
    const featEl = $('discover-featured');
    if (!chartsEl.children.length) chartsEl.innerHTML = '<div class="muted small">加载榜单中...</div>';
    featEl.innerHTML = '<div class="muted small">加载精选歌单中...</div>';
    try {
      const d = await api(`/api/v1/discover?cat=${encodeURIComponent(state.discoverCat)}`);
      // Categories
      const catsEl = $('discover-cats');
      catsEl.innerHTML = '';
      (d.categories || []).forEach((c) => {
        const b = document.createElement('button');
        b.className = 'pill' + (c === state.discoverCat ? ' active' : '');
        b.textContent = c;
        b.onclick = () => loadDiscover(c);
        catsEl.appendChild(b);
      });

      // Charts vs Child Mode
      const isChild = !!d.is_child;
      $('discover-charts-wrap').classList.toggle('hidden', isChild || !(d.charts || []).length);
      $('discover-featured-title').textContent = isChild ? '🎵 精选儿歌与儿童音乐' : '精选歌单';

      chartsEl.innerHTML = '';
      (d.charts || []).forEach((item) => {
        const card = document.createElement('div');
        card.className = 'chart-card';
        card.innerHTML = `
          <div class="cover-wrap">
            <img src="${esc(item.cover_url)}" loading="lazy" alt="" />
            ${item.subtitle ? `<span class="cover-pill">${esc(item.subtitle)}</span>` : ''}
          </div>
          <div class="card-title">${esc(item.name)}</div>
        `;
        card.onclick = () => openDiscoverPlaylist(item.id);
        chartsEl.appendChild(card);
      });

      // Featured (or Kids Music)
      featEl.innerHTML = '';
      (d.featured || []).forEach((item) => {
        const card = document.createElement('div');
        card.className = 'feat-card';
        card.innerHTML = `
          <div class="cover-wrap">
            <img src="${esc(item.cover_url)}" loading="lazy" alt="" />
            ${item.play_count ? `<span class="cover-pill">▶ ${fmtCount(item.play_count)}</span>` : ''}
          </div>
          <div class="card-title">${esc(item.name)}</div>
        `;
        card.onclick = () => openDiscoverPlaylist(item.id);
        featEl.appendChild(card);
      });

      // Kids Stories section (Child Mode)
      const storiesWrap = $('discover-stories-wrap');
      const storiesEl = $('discover-stories');
      const stories = d.kids_stories || [];
      storiesWrap.classList.toggle('hidden', !isChild || !stories.length);
      storiesEl.innerHTML = '';
      stories.forEach((item) => {
        const card = document.createElement('div');
        card.className = 'feat-card';
        card.innerHTML = `
          <div class="cover-wrap">
            <img src="${esc(item.cover_url)}" loading="lazy" alt="" />
            ${item.track_count ? `<span class="cover-pill">${item.track_count}集</span>` : ''}
          </div>
          <div class="card-title">${esc(item.name)}</div>
        `;
        card.onclick = () => openDiscoverPlaylist(item.id);
        storiesEl.appendChild(card);
      });
    } catch (e) {
      featEl.innerHTML = `<div class="card error-text">${esc(e.message)}</div>`;
    }
  }

  async function openDiscoverPlaylist(id, fromSearch) {
    const isSearch = !!fromSearch || state.activeTab === 'search';
    const detail = isSearch ? $('search-detail') : $('discover-detail');
    const backLabel = isSearch ? '← 返回搜索' : '← 返回主页';
    const goBack = () => {
      detail.classList.add('hidden');
      if (isSearch) {
        if ($('search-input').value.trim()) $('search-results').classList.remove('hidden');
        else $('search-browse').classList.remove('hidden');
      } else {
        $('discover-home').classList.remove('hidden');
      }
    };
    if (isSearch) {
      $('search-browse').classList.add('hidden');
      $('search-results').classList.add('hidden');
    } else {
      $('discover-home').classList.add('hidden');
    }
    detail.classList.remove('hidden');
    detail.innerHTML = '<div class="card muted small">正在拉取歌单曲目...</div>';
    try {
      const d = await api(`/api/v1/discover/playlist/${encodeURIComponent(id)}`);
      const pl = d.playlist;
      const tracks = d.tracks || [];
      detail.innerHTML = '';

      const head = document.createElement('div');
      head.className = 'section-head';
      head.innerHTML = `<button class="btn small" data-back="1">${backLabel}</button><span class="muted small">共 ${tracks.length} 首</span>`;
      detail.appendChild(head);
      head.querySelector('[data-back="1"]').onclick = goBack;

      const hero = document.createElement('div');
      hero.className = 'detail-hero';
      hero.innerHTML = `
        <img class="detail-cover" src="${esc(normalizeCover(pl.cover_url))}" alt="" />
        <div class="detail-info">
          <div class="detail-title">${esc(pl.name)}</div>
          <div class="muted small">${esc((pl.description || '网易云官方歌单/榜单').slice(0, 70))}</div>
        </div>
      `;
      detail.appendChild(hero);

      const saveBtn = document.createElement('button');
      saveBtn.className = 'btn small';
      saveBtn.textContent = '📥 存为歌单';
      saveBtn.onclick = async () => {
        toast('正在保存到我的歌单...');
        try {
          await api('/api/v1/import/netease/playlist', {
            method: 'POST',
            body: JSON.stringify({ playlist_id: String(pl.id), target: 'playlist' }),
          });
          toast(`已保存「${pl.name}」，小爱可直接语音点播`);
          loadPlaylists();
        } catch (err) { toast(err.message); }
      };
      detail.appendChild(makePlayAllBar(tracks, `好的，开始播放${pl.name}`, [saveBtn]));

      const listBox = document.createElement('div');
      detail.appendChild(listBox);
      renderTracks(listBox, tracks);
    } catch (e) {
      detail.innerHTML = `<div class="section-head"><button class="btn small" data-back="1">${backLabel}</button></div><div class="card error-text">${esc(e.message)}</div>`;
      detail.querySelector('[data-back="1"]').onclick = goBack;
    }
  }

  // --- Search Tab ---
  function renderSearchBrowse() {
    const grid = $('search-browse-grid');
    if (!grid) return;
    const isChild = !!(state.user && state.user.is_child);
    const tiles = isChild
      ? [
          { q: '儿歌', label: '🎵 热门儿歌', bg: 'linear-gradient(135deg,#fa2d48,#ff6b81)' },
          { q: '儿童睡前故事', label: '🌙 睡前故事', bg: 'linear-gradient(135deg,#6366f1,#8b5cf6)' },
          { q: '幼儿绘本故事', label: '📖 绘本童话', bg: 'linear-gradient(135deg,#f59e0b,#f97316)' },
          { q: '英文儿歌', label: '🔤 英文启蒙', bg: 'linear-gradient(135deg,#10b981,#14b8a6)' },
          { q: '古诗儿歌', label: '📜 古诗国学', bg: 'linear-gradient(135deg,#ec4899,#f43f5e)' },
          { q: '宝宝轻音乐', label: '☁️ 哄睡轻音乐', bg: 'linear-gradient(135deg,#3b82f6,#06b6d4)' },
        ]
      : [
          { q: '华语流行', label: '🎤 华语流行', bg: 'linear-gradient(135deg,#fa2d48,#ff6b81)' },
          { q: '粤语经典', label: '💿 粤语经典', bg: 'linear-gradient(135deg,#6366f1,#8b5cf6)' },
          { q: '周杰伦', label: '🎹 热门歌手', bg: 'linear-gradient(135deg,#f59e0b,#f97316)' },
          { q: '轻音乐', label: '🌿 轻音乐', bg: 'linear-gradient(135deg,#10b981,#14b8a6)' },
          { q: '民谣', label: '🎸 治愈民谣', bg: 'linear-gradient(135deg,#ec4899,#f43f5e)' },
          { q: '儿童故事', label: '🧸 儿歌与故事', bg: 'linear-gradient(135deg,#3b82f6,#06b6d4)' },
        ];
    grid.innerHTML = '';
    tiles.forEach((it) => {
      const el = document.createElement('div');
      el.className = 'browse-tile';
      el.style.background = it.bg;
      el.textContent = it.label;
      el.onclick = () => {
        $('search-input').value = it.q;
        runSearch(it.q);
      };
      grid.appendChild(el);
    });
  }

  function showSearchBrowse() {
    $('search-results').classList.add('hidden');
    $('search-detail').classList.add('hidden');
    $('search-browse').classList.remove('hidden');
  }

  $('search-input').addEventListener('input', () => {
    if (!$('search-input').value.trim()) showSearchBrowse();
  });

  async function runSearch(q) {
    if (!q) return showSearchBrowse();
    $('search-browse').classList.add('hidden');
    $('search-detail').classList.add('hidden');
    const box = $('search-results');
    box.classList.remove('hidden');
    box.innerHTML = '<div class="card muted small">搜索中...</div>';
    try {
      const d = await api(`/api/v1/search?q=${encodeURIComponent(q)}`);
      box.innerHTML = '';
      const backBar = document.createElement('div');
      backBar.className = 'section-head';
      backBar.innerHTML = `<button class="btn small" id="btn-clear-search">← 清除</button><span class="muted small">“${esc(q)}”</span>`;
      box.appendChild(backBar);
      $('btn-clear-search').onclick = () => { $('search-input').value = ''; showSearchBrowse(); };

      if (d.playlists && d.playlists.length) {
        const hPl = document.createElement('h3');
        box.appendChild(hPl);
        const plScroll = document.createElement('div');
        plScroll.className = 'h-scroll';
        let shown = 0;
        const total = d.playlist_total || d.playlists.length;
        const updateTitle = () => { hPl.textContent = `相关歌单 (${shown}${total > shown ? ' / ' + total : ''})`; };
        const addCards = (items) => {
          items.forEach((item) => {
            const card = document.createElement('div');
            card.className = 'chart-card';
            card.innerHTML = `
              <div class="cover-wrap">
                <img src="${esc(item.cover_url)}" loading="lazy" alt="" />
                ${item.track_count ? `<span class="cover-pill">${item.track_count}首</span>` : ''}
              </div>
              <div class="card-title">${esc(item.name)}</div>
            `;
            card.onclick = () => openDiscoverPlaylist(item.id, true);
            if (moreCard && moreCard.parentNode === plScroll) plScroll.insertBefore(card, moreCard);
            else plScroll.appendChild(card);
          });
          shown += items.length;
          updateTitle();
        };
        let moreCard = null;
        let loadingMore = false;
        const syncMoreCard = () => {
          if (total > shown && !moreCard) {
            moreCard = document.createElement('div');
            moreCard.className = 'chart-card more-card';
            moreCard.innerHTML = '<div class="more-inner">更多歌单 ›</div>';
            moreCard.onclick = async () => {
              if (loadingMore) return;
              loadingMore = true;
              moreCard.firstChild.textContent = '加载中...';
              try {
                const r2 = await api(`/api/v1/search/playlists?q=${encodeURIComponent(q)}&offset=${shown}&limit=20`);
                const items = r2.playlists || [];
                addCards(items);
                if (!items.length || shown >= (r2.playlist_total || total)) {
                  moreCard.remove();
                } else {
                  moreCard.firstChild.textContent = '更多歌单 ›';
                  plScroll.scrollLeft = plScroll.scrollWidth;
                }
              } catch (err) {
                moreCard.firstChild.textContent = '更多歌单 ›';
                toast(err.message);
              } finally {
                loadingMore = false;
              }
            };
            plScroll.appendChild(moreCard);
          }
        };
        addCards(d.playlists);
        syncMoreCard();
        box.appendChild(plScroll);
      }

      if (d.albums && d.albums.length) {
        const hAl = document.createElement('h3');
        hAl.textContent = `相关专辑 (${d.albums.length})`;
        box.appendChild(hAl);
        const alScroll = document.createElement('div');
        alScroll.className = 'h-scroll';
        d.albums.forEach((al) => {
          const card = document.createElement('div');
          card.className = 'chart-card';
          const pill = sourceLabel(al.source) + (al.publish_year ? ' · ' + al.publish_year : '');
          card.innerHTML = `
            <div class="cover-wrap">
              <img src="${esc(normalizeCover(al.cover_url))}" loading="lazy" alt="" />
              <span class="cover-pill">${esc(pill)}</span>
            </div>
            <div class="card-title">${esc(al.name)}</div>
            ${al.artist_name ? `<div class="card-sub">${esc(al.artist_name)}</div>` : ''}
          `;
          card.onclick = () => openAlbumPage(al.id, al.name, al.artist_name || '', al.source || '');
          alScroll.appendChild(card);
        });
        box.appendChild(alScroll);
      }

      const combined = [...(d.local || []), ...(d.online || [])];
      if (combined.length) {
        box.appendChild(makePlayAllBar(combined, `好的，播放${q}搜索结果`));
      }
      if (d.local && d.local.length) {
        const h = document.createElement('div');
        h.className = 'muted small'; h.style.margin = '4px 0 8px'; h.textContent = `本地曲库 (${d.local.length})`;
        const c = document.createElement('div');
        box.append(h, c);
        renderTracks(c, d.local);
      }
      const h2 = document.createElement('div');
      h2.className = 'muted small'; h2.style.margin = '10px 0 8px';
      h2.textContent = `在线结果 (${(d.online || []).length})`;
      const c2 = document.createElement('div');
      box.append(h2, c2);
      renderTracks(c2, d.online || []);
    } catch (err) {
      box.innerHTML = `<div class="card error-text">${esc(err.message)}</div>`;
    }
  }

  $('search-form').onsubmit = (e) => {
    e.preventDefault();
    runSearch($('search-input').value.trim());
  };

  // --- Library (Playlists, Favorites & History) ---
  function renderSidebarPlaylists() {
    const sb = $('sidebar-playlists');
    if (!sb) return;
    sb.innerHTML = '';
    const favBtn = document.createElement('button');
    favBtn.type = 'button';
    favBtn.className = 'side-pl-item';
    favBtn.innerHTML = '<span style="width:24px;text-align:center">❤️</span><span class="side-pl-name">我喜欢的音乐</span>';
    favBtn.onclick = () => { switchTab('playlists'); openFavorites(); };
    sb.appendChild(favBtn);

    const histBtn = document.createElement('button');
    histBtn.type = 'button';
    histBtn.className = 'side-pl-item';
    histBtn.innerHTML = '<span style="width:24px;text-align:center">🕘</span><span class="side-pl-name">最近播放</span>';
    histBtn.onclick = () => { switchTab('playlists'); openHistory(false); };
    sb.appendChild(histBtn);

    (state.playlists || []).forEach((p) => {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'side-pl-item';
      btn.innerHTML = `<img class="side-pl-thumb" src="${esc(normalizeCover(p.cover_url))}" loading="lazy" alt="" /><span class="side-pl-name">${esc(p.name)}</span>`;
      btn.onclick = () => { switchTab('playlists'); openPlaylistDetail(p.id); };
      sb.appendChild(btn);
    });
  }

  async function loadPlaylists() {
    $('playlist-detail').classList.add('hidden');
    $('playlists-list-wrap').classList.remove('hidden');
    try {
      const [favRes, plRes] = await Promise.all([api('/api/v1/favorites'), api('/api/v1/playlists')]);
      const favTracks = favRes.tracks || [];
      state.playlists = plRes.playlists || [];
      renderSidebarPlaylists();
      const box = $('playlists-list');
      box.innerHTML = '';

      const quickGrid = document.createElement('div');
      quickGrid.className = 'lib-quick-grid';

      const favCover = (favTracks.length && favTracks[0].pic_url) ? normalizeCover(favTracks[0].pic_url) : '/icon.svg';
      const favCard = document.createElement('div');
      favCard.className = 'fav-hero-card';
      favCard.style.marginBottom = '0';
      favCard.innerHTML = `
        <div class="fav-hero-left">
          <img class="fav-hero-cover" src="${esc(favCover)}" alt="" />
          <div style="min-width:0">
            <div class="fav-hero-title">❤️ 我的收藏</div>
            <div class="muted small">${favTracks.length} 首 · 与网易云和小爱同步</div>
          </div>
        </div>
        <div style="display:flex;align-items:center;gap:8px;flex-shrink:0">
          ${favTracks.length ? '<button type="button" class="icon-btn primary" id="btn-quick-play-fav" title="播放我的收藏">▶️</button>' : ''}
          <span>›</span>
        </div>
      `;
      favCard.onclick = () => openFavorites();
      quickGrid.appendChild(favCard);

      const histCard = document.createElement('div');
      histCard.className = 'lib-quick-card';
      histCard.innerHTML = `
        <div class="fav-hero-left">
          <div class="fav-hero-cover" style="display:flex;align-items:center;justify-content:center;font-size:24px;background:#23252f">🕘</div>
          <div style="min-width:0">
            <div class="fav-hero-title">最近播放</div>
            <div class="muted small">手机、小爱与网易云云端记录</div>
          </div>
        </div>
        <span>›</span>
      `;
      histCard.onclick = () => openHistory(false);
      quickGrid.appendChild(histCard);
      box.appendChild(quickGrid);

      const qFavBtn = $('btn-quick-play-fav');
      if (qFavBtn) {
        qFavBtn.onclick = (ev) => {
          ev.stopPropagation();
          playLocalQueue(favTracks, 0);
        };
      }

      if (!state.playlists.length) {
        const empty = document.createElement('div');
        empty.className = 'card muted small';
        empty.textContent = '暂无歌单，点右上角「+ 新建」或「🔄 同步」';
        box.appendChild(empty);
        return;
      }

      const grid = document.createElement('div');
      grid.className = 'grid-cards';
      state.playlists.forEach((p) => {
        const card = document.createElement('div');
        card.className = 'feat-card';
        const cover = normalizeCover(p.cover_url);
        const topTag = p.source_type === 'wy' ? '<span class="cover-badge-tl">网易云</span>' : '';
        const countPill = p.track_count ? `<span class="cover-pill">${p.track_count}首</span>` : '';
        card.innerHTML = `
          <div class="cover-wrap">
            <img src="${esc(cover)}" loading="lazy" alt="" />
            ${topTag}
            ${countPill}
          </div>
          <div class="card-title">${esc(p.name)}</div>
        `;
        card.onclick = () => openPlaylistDetail(p.id);
        grid.appendChild(card);
      });
      box.appendChild(grid);
    } catch (e) {
      toast(e.message);
    }
  }

  async function openFavorites() {
    $('playlists-list-wrap').classList.add('hidden');
    const detail = $('playlist-detail');
    detail.classList.remove('hidden');
    detail.innerHTML = '<div class="card muted small">加载收藏...</div>';
    try {
      const d = await api('/api/v1/favorites');
      const tracks = d.tracks || [];
      const cover = (tracks.length && tracks[0].pic_url) ? normalizeCover(tracks[0].pic_url) : '/icon.svg';
      detail.innerHTML = `
        <div class="section-head">
          <button class="btn small" id="btn-back-pl">← 返回资料库</button>
          <span class="muted small">共 ${tracks.length} 首</span>
        </div>
        <div class="detail-hero">
          <img class="detail-cover" src="${esc(cover)}" alt="" />
          <div class="detail-info">
            <div class="detail-title">❤️ 我的收藏</div>
            <div class="muted small">对小爱说“播放我的收藏”或“收藏这首歌”</div>
          </div>
        </div>
      `;
      $('btn-back-pl').onclick = loadPlaylists;
      if (tracks.length) detail.appendChild(makePlayAllBar(tracks, `好的，播放我的收藏，共${tracks.length}首歌`));
      const listBox = document.createElement('div');
      detail.appendChild(listBox);
      renderTracks(listBox, tracks, { removeFav: true });
    } catch (e) {
      toast(e.message);
    }
  }

  async function openHistory(refresh) {
    $('playlists-list-wrap').classList.add('hidden');
    const detail = $('playlist-detail');
    detail.classList.remove('hidden');
    detail.innerHTML = '<div class="card muted small">加载最近播放...</div>';
    try {
      const d = await api(refresh ? '/api/v1/history?refresh=1' : '/api/v1/history');
      const items = d.items || [];
      detail.innerHTML = `
        <div class="section-head">
          <button class="btn small" id="btn-back-pl">← 返回资料库</button>
          <h3>🕘 最近播放 (${items.length})</h3>
          <button class="btn small" id="btn-refresh-history-in">🔄 刷新</button>
        </div>
      `;
      $('btn-back-pl').onclick = loadPlaylists;
      $('btn-refresh-history-in').onclick = () => openHistory(true);
      if (!items.length) {
        const empty = document.createElement('div');
        empty.className = 'card muted small';
        empty.textContent = '暂无播放记录';
        detail.appendChild(empty);
        return;
      }
      const tracks = items.map((i) => i.track);
      detail.appendChild(makePlayAllBar(tracks, '好的，播放最近听过的歌曲'));
      const listBox = document.createElement('div');
      listBox.className = 'track-list';
      items.forEach((it, idx) => {
        const t = it.track;
        const row = document.createElement('div');
        row.className = 'track-row';
        row.dataset.tkey = t.track_key || (t.source + ':' + t.source_id + ':' + t.name);
        const dev = it.device === 'xiaoai' ? '🔊 小爱' : (it.device === 'netease' ? '☁️ 网易云' : '📱 手机');
        const cover = normalizeCover(t.pic_url);
        row.innerHTML = `
          <img class="track-cover" src="${esc(cover)}" loading="lazy" alt="" />
          <div class="track-meta">
            <div class="track-name">${esc(t.name)}</div>
            <div class="track-sub">${buildMetaLinksHTML(t.singer, t.album, t.source, t.artist_id, t.album_id)} · ${dev} · ${esc((it.played_at || '').slice(5, 16).replace('T', ' '))}</div>
          </div>
          <div class="track-actions">
            <button class="icon-btn primary" data-act="play">▶️</button>
            <button class="icon-btn" data-act="cast">🔊</button>
          </div>
        `;
        bindMetaLinks(row, false);
        row.querySelector('.track-cover').onclick = () => playLocalQueue(tracks, idx);
        row.querySelector('.track-meta').onclick = () => playLocalQueue(tracks, idx);
        row.querySelector('[data-act="play"]').onclick = () => playLocalQueue(tracks, idx);
        row.querySelector('[data-act="cast"]').onclick = () => castToSpeaker(tracks, idx, '');
        listBox.appendChild(row);
      });
      detail.appendChild(listBox);
      highlightPlayingTracks();
    } catch (e) {
      toast(e.message);
    }
  }

  async function openPlaylistDetail(id) {
    $('playlists-list-wrap').classList.add('hidden');
    const detail = $('playlist-detail');
    detail.classList.remove('hidden');
    detail.innerHTML = '<div class="card muted small">加载歌单...</div>';
    try {
      const d = await api(`/api/v1/playlists/${id}`);
      const pl = d.playlist;
      const tracks = d.tracks || [];
      const cover = pl.cover_url ? normalizeCover(pl.cover_url) : ((tracks.length && tracks[0].pic_url) ? normalizeCover(tracks[0].pic_url) : '/icon.svg');
      detail.innerHTML = `
        <div class="section-head">
          <button class="btn small" id="btn-back-pl">← 返回资料库</button>
          <div style="display:flex;gap:6px">
            ${pl.source_type === 'wy' ? '<button class="btn small" id="btn-sync-pl">🔄 同步</button>' : ''}
            <button class="btn small danger" id="btn-del-pl">删</button>
          </div>
        </div>
        <div class="detail-hero">
          <img class="detail-cover" src="${esc(cover)}" alt="" />
          <div class="detail-info">
            <div class="detail-title">${esc(pl.name)}</div>
            <div class="muted small">${tracks.length} 首 · 对小爱说“播放歌单${esc(pl.name)}”</div>
          </div>
        </div>
      `;
      $('btn-back-pl').onclick = loadPlaylists;
      $('btn-del-pl').onclick = async () => {
        if (!confirm(`确定删除歌单「${pl.name}」？`)) return;
        await api(`/api/v1/playlists/${id}`, { method: 'DELETE' });
        toast('已删除');
        loadPlaylists();
      };
      const syncBtn = $('btn-sync-pl');
      if (syncBtn) syncBtn.onclick = async () => {
        toast('正在从网易云同步...');
        try {
          await api(`/api/v1/playlists/${id}/sync`, { method: 'POST', body: '{}' });
          toast('同步完成');
          openPlaylistDetail(id);
        } catch (e) { toast(e.message); }
      };
      if (tracks.length) detail.appendChild(makePlayAllBar(tracks, `好的，播放歌单${pl.name}`));
      const listBox = document.createElement('div');
      detail.appendChild(listBox);
      renderTracks(listBox, tracks);
    } catch (e) {
      toast(e.message);
    }
  }

  $('btn-new-playlist').onclick = async () => {
    const name = prompt('输入新歌单名称：');
    if (!name || !name.trim()) return;
    try {
      const d = await api('/api/v1/playlists', { method: 'POST', body: JSON.stringify({ name: name.trim(), visibility: 'family' }) });
      toast(d.cloud_synced ? '已在网易云创建歌单' : '创建成功');
      loadPlaylists();
    } catch (e) { toast(e.message); }
  };

  $('btn-sync-all-pl').onclick = async () => {
    toast('正在从网易云同步歌单与收藏...');
    try {
      await Promise.all([
        api('/api/v1/playlists?refresh=1'),
        api('/api/v1/favorites?refresh=1'),
      ]);
      toast('同步完成');
      loadPlaylists();
    } catch (e) { toast(e.message); }
  };

  // --- Speaker Remote & Voice History ---
  async function loadSpeakerStatus() {
    try {
      const s = await api('/api/v1/speaker/status');
      const dev = s.device || {};
      const devName = dev.name || '小爱';
      state.speakerName = devName;
      const label = dev.connected ? devName : `${devName}(离线)`;
      $('tab-speaker-label').textContent = label;
      $('side-speaker-label').textContent = label;
      if (state.activeTab === 'speaker') $('page-title').textContent = devName;
      const statusDot = dev.connected ? '🟢 在线' : '⚪ 离线';
      const modelTag = dev.model ? ` (${dev.model})` : '';
      $('speaker-device-title').textContent = `${devName}${modelTag} · ${statusDot}`;
      const map = { idle: '空闲', playing: '正在播放', paused: '已暂停' };
      const tr = s.track || s.current;
      const cur = tr && tr.name ? `${tr.name}${tr.singer ? ' - ' + tr.singer : ''}` : '无正在播放的歌曲';
      $('speaker-now').textContent = `[${map[s.state] || s.state}] ${cur}`;
      const spCov = $('speaker-cover');
      if (tr && tr.pic_url) {
        spCov.src = normalizeCover(tr.pic_url);
        spCov.classList.remove('hidden');
      } else {
        spCov.classList.add('hidden');
      }
    } catch (e) {
      $('speaker-now').textContent = e.message;
    }
  }

  async function loadSpeakerHistory() {
    const scopeEl = $('speaker-history-scope');
    const box = $('speaker-history-list');
    box.innerHTML = '<div class="card muted small">加载语音历史...</div>';
    try {
      const d = await api('/api/v1/speaker/history?limit=80');
      if (d.scope === 'all') {
        scopeEl.textContent = '管理员视图：显示全部小爱语音历史（含声纹标注）';
      } else if (d.scope === 'voiceprint') {
        scopeEl.textContent = `仅显示声纹「${d.voiceprint_name || '已绑定'}」的小爱语音历史`;
      } else {
        scopeEl.textContent = d.hint || '未绑定声纹';
      }
      const items = d.items || [];
      box.innerHTML = '';
      if (!items.length) {
        box.innerHTML = `<div class="card muted small">${esc(d.hint || '暂无小爱语音记录')}</div>`;
        return;
      }
      const routeMap = {
        music: '🎵 音乐',
        chat_ai: '🤖 AI',
        interrupt: '⏹ 打断',
        native_xiaoai: '🔊 原生小爱',
      };
      items.forEach((it) => {
        const row = document.createElement('div');
        row.className = 'track-row';
        const ts = (it.ts || '').slice(5, 16).replace('T', ' ');
        const routeLabel = routeMap[it.route] || it.route || '';
        const vpHtml = it.speaker_name
          ? `<span class="vp-badge">🎙 ${esc(it.speaker_name)}</span>`
          : (d.scope === 'all' ? '<span class="vp-badge muted-badge">未识别声纹</span>' : '');
        row.innerHTML = `
          <div class="track-meta">
            <div class="track-name">${esc(it.text)}</div>
            <div class="track-sub">${vpHtml} <span class="badge">${esc(routeLabel)}</span> · ${esc(ts)}</div>
          </div>
        `;
        box.appendChild(row);
      });
    } catch (e) {
      box.innerHTML = `<div class="card error-text">${esc(e.message)}</div>`;
    }
  }
  $('btn-refresh-speaker-history').onclick = loadSpeakerHistory;
  document.querySelectorAll('[data-ctl]').forEach((btn) => {
    btn.onclick = async () => {
      try {
        await api('/api/v1/speaker/control', { method: 'POST', body: JSON.stringify({ action: btn.dataset.ctl }) });
        toast('指令已发送');
        setTimeout(loadSpeakerStatus, 500);
      } catch (e) { toast(e.message); }
    };
  });

  // --- NetEase QR Auth & Binding ---
  function stopQRPoll() {
    if (state.qrTimer) {
      clearInterval(state.qrTimer);
      state.qrTimer = null;
    }
  }

  async function loadNetEaseBinding() {
    try {
      const d = await api('/api/v1/netease/binding');
      state.wyBinding = d.bound ? d.binding : null;
      const btn = $('btn-open-wy-auth');
      if (state.wyBinding) {
        btn.textContent = `☁️ ${state.wyBinding.wy_nickname}`;
        const av = normalizeCover(state.wyBinding.wy_avatar);
        $('topbar-avatar').src = av;
        $('sidebar-avatar').src = av;
        $('daily-banner').classList.remove('hidden');
        $('daily-banner-sub').textContent = `${state.wyBinding.wy_nickname} 的网易云日推 · 小爱可说“播放每日推荐”`;
      } else {
        btn.textContent = '☁️ 绑定网易云';
        $('topbar-avatar').src = '/icon.svg';
        $('sidebar-avatar').src = '/icon.svg';
        $('daily-banner').classList.add('hidden');
      }
    } catch (_) {}
  }

  async function startWYQRFlow() {
    stopQRPoll();
    $('wy-bound-pane').classList.add('hidden');
    $('wy-qr-pane').classList.remove('hidden');
    $('wy-qr-img').src = '';
    $('wy-qr-status').textContent = '正在生成二维码...';
    try {
      const d = await api('/api/v1/netease/qr/create', { method: 'POST', body: '{}' });
      $('wy-qr-img').src = d.qr_img;
      $('wy-qr-status').textContent = '等待网易云 App 扫码...';
      const key = d.key;
      state.qrTimer = setInterval(async () => {
        try {
          const st = await api(`/api/v1/netease/qr/check?key=${encodeURIComponent(key)}`);
          if (st.code === 801) {
            $('wy-qr-status').textContent = '等待网易云 App 扫码...';
          } else if (st.code === 802) {
            $('wy-qr-status').textContent = `已扫码（${st.nickname || ''}），请在手机网易云点击确认登录`;
          } else if (st.code === 800) {
            stopQRPoll();
            $('wy-qr-status').textContent = '二维码已过期，请点击下方「刷新二维码」';
          } else if (st.code === 803) {
            stopQRPoll();
            $('wy-qr-status').textContent = '✅ 绑定成功！';
            toast('网易云账号绑定成功');
            await loadNetEaseBinding();
            $('wy-auth-modal').classList.add('hidden');
          }
        } catch (err) {
          stopQRPoll();
          $('wy-qr-status').textContent = '查询失败: ' + err.message;
        }
      }, 2000);
    } catch (e) {
      $('wy-qr-status').textContent = '生成失败: ' + e.message;
    }
  }

  $('btn-open-wy-auth').onclick = () => {
    $('profile-modal').classList.add('hidden');
    $('wy-auth-modal').classList.remove('hidden');
    if (state.wyBinding) {
      stopQRPoll();
      $('wy-qr-pane').classList.add('hidden');
      $('wy-bound-pane').classList.remove('hidden');
      $('wy-bound-avatar').src = state.wyBinding.wy_avatar || '/icon.svg';
      $('wy-bound-nick').textContent = state.wyBinding.wy_nickname;
      $('wy-bound-uid').textContent = `网易云 UID: ${state.wyBinding.wy_uid}`;
    } else {
      startWYQRFlow();
    }
  };
  $('btn-close-wy-auth').onclick = () => { stopQRPoll(); $('wy-auth-modal').classList.add('hidden'); };
  $('btn-refresh-qr').onclick = startWYQRFlow;
  $('btn-rebind-wy').onclick = startWYQRFlow;
  $('btn-unbind-wy').onclick = async () => {
    if (!confirm('确定解除当前用户的网易云账号绑定？')) return;
    await api('/api/v1/netease/binding', { method: 'DELETE' });
    toast('已解除绑定');
    await loadNetEaseBinding();
    $('wy-auth-modal').classList.add('hidden');
  };

  $('daily-banner').onclick = async () => {
    $('discover-home').classList.add('hidden');
    $('search-results').classList.add('hidden');
    const detail = $('discover-detail');
    detail.classList.remove('hidden');
    detail.innerHTML = '<div class="card muted small">正在拉取你的网易云每日推荐...</div>';
    try {
      const d = await api('/api/v1/netease/daily');
      const tracks = d.tracks || [];
      detail.innerHTML = '';
      const head = document.createElement('div');
      head.className = 'section-head';
      head.innerHTML = `<button class="btn small" id="btn-back-disc">← 返回发现</button><span class="muted small">共 ${tracks.length} 首</span>`;
      detail.appendChild(head);
      $('btn-back-disc').onclick = showDiscoverHome;

      const hero = document.createElement('div');
      hero.className = 'detail-hero';
      hero.innerHTML = `
        <img class="detail-cover" src="${esc((d.binding && d.binding.wy_avatar) || '/icon.svg')}" alt="" />
        <div class="detail-info">
          <div class="detail-title">📅 今日每日推荐</div>
          <div class="muted small">基于 ${esc((d.binding && d.binding.wy_nickname) || '已绑定账号')} 的网易云口味实时生成</div>
        </div>
      `;
      detail.appendChild(hero);
      if (tracks.length) detail.appendChild(makePlayAllBar(tracks, `好的，播放今日每日推荐，共${tracks.length}首歌`));
      const listBox = document.createElement('div');
      detail.appendChild(listBox);
      renderTracks(listBox, tracks);
    } catch (e) {
      detail.innerHTML = `<div class="section-head"><button class="btn small" id="btn-back-disc">← 返回发现</button></div><div class="card error-text">${esc(e.message)}</div>`;
      $('btn-back-disc').onclick = showDiscoverHome;
    }
  };

  // --- NetEase Import Modal ---
  function renderWYPlaylistPicker(box, pls, cookie) {
    box.innerHTML = '';
    pls.forEach((p) => {
      const row = document.createElement('div');
      row.className = 'track-row';
      const tag = p.is_liked ? '喜欢' : (p.is_created ? '自建' : '收藏');
      row.innerHTML = `
        <div class="track-meta">
          <div class="track-name">${esc(p.name)} <span class="badge">${tag}</span></div>
          <div class="track-sub">${p.track_count} 首 · ID:${p.id}</div>
        </div>
        <div class="track-actions">
          <button class="btn small primary" data-imp="playlist">导歌单</button>
          ${p.is_liked ? '<button class="btn small" data-imp="favorites">导收藏</button>' : ''}
        </div>
      `;
      row.querySelector('[data-imp="playlist"]').onclick = () => importWYPlaylist(p.id, cookie, 'playlist');
      const favBtn = row.querySelector('[data-imp="favorites"]');
      if (favBtn) favBtn.onclick = () => importWYPlaylist(p.id, cookie, 'favorites');
      box.appendChild(row);
    });
  }

  async function loadMyWYPlaylists() {
    const box = $('wy-my-playlists');
    if (!state.wyBinding) {
      $('imp-mine-tip').textContent = '尚未绑定网易云账号，请先点击顶栏「绑定网易云」扫码，或切换到「按 UID 导入」。';
      box.innerHTML = '';
      return;
    }
    $('imp-mine-tip').textContent = `正在拉取 ${state.wyBinding.wy_nickname} 的全部歌单（含私密喜欢的音乐）...`;
    try {
      const d = await api('/api/v1/netease/my-playlists');
      const pls = d.playlists || [];
      $('imp-mine-tip').textContent = `${state.wyBinding.wy_nickname} 共有 ${pls.length} 个歌单，点击右侧即可导入：`;
      renderWYPlaylistPicker(box, pls, '');
    } catch (e) {
      $('imp-mine-tip').textContent = '拉取失败: ' + e.message;
    }
  }

  function switchImportTab(mode) {
    ['mine', 'uid', 'pl'].forEach((m) => {
      $(`imp-${m}-pane`).classList.toggle('hidden', m !== mode);
      $(`imp-mode-${m}`).classList.toggle('primary', m === mode);
    });
    if (mode === 'mine') loadMyWYPlaylists();
  }

  $('btn-open-import').onclick = () => {
    $('import-modal').classList.remove('hidden');
    switchImportTab(state.wyBinding ? 'mine' : 'uid');
  };
  $('btn-close-import').onclick = () => $('import-modal').classList.add('hidden');
  $('imp-mode-mine').onclick = () => switchImportTab('mine');
  $('imp-mode-uid').onclick = () => switchImportTab('uid');
  $('imp-mode-pl').onclick = () => switchImportTab('pl');

  $('btn-fetch-wy-user').onclick = async () => {
    const uid = $('wy-uid-input').value.trim();
    const cookie = $('wy-cookie-uid').value.trim();
    if (!uid) return toast('请输入网易云 UID 或主页链接');
    $('import-status').textContent = '正在拉取网易云用户歌单...';
    try {
      const d = await api('/api/v1/import/netease/user', { method: 'POST', body: JSON.stringify({ uid, cookie }) });
      const pls = d.playlists || [];
      $('import-status').textContent = `找到 ${pls.length} 个歌单，点击右侧按钮导入：`;
      renderWYPlaylistPicker($('wy-user-playlists'), pls, cookie);
    } catch (e) {
      $('import-status').textContent = '拉取失败: ' + e.message;
    }
  };

  async function importWYPlaylist(playlistId, cookie, target) {
    $('import-status').textContent = '正在导入曲目（歌单较大时需几秒）...';
    try {
      const d = await api('/api/v1/import/netease/playlist', {
        method: 'POST',
        body: JSON.stringify({ playlist_id: playlistId, cookie, target }),
      });
      if (d.mode === 'favorites') {
        $('import-status').textContent = `✅ 已合并 ${d.track_count} 首到我的收藏`;
      } else {
        $('import-status').textContent = `✅ 已导入歌单「${d.playlist.name}」(${d.playlist.track_count} 首)`;
      }
      toast('导入成功');
      loadPlaylists();
    } catch (e) {
      $('import-status').textContent = '导入失败: ' + e.message;
    }
  }

  $('btn-import-pl-as-list').onclick = () => importWYPlaylist($('wy-pl-input').value.trim(), $('wy-cookie-pl').value.trim(), 'playlist');
  $('btn-import-pl-as-fav').onclick = () => importWYPlaylist($('wy-pl-input').value.trim(), $('wy-cookie-pl').value.trim(), 'favorites');

  // --- Tabs & Sidebar Navigation ---
  function switchTab(tab) {
    clearEntityView();
    state.activeTab = tab;
    const titles = {
      discover: '主页',
      playlists: '资料库',
      search: '搜索',
      speaker: state.speakerName || '小爱',
    };
    $('page-title').textContent = titles[tab] || '家庭音乐';
    document.querySelectorAll('.tab-btn, .side-nav-btn').forEach((b) => {
      b.classList.toggle('active', b.dataset.tab === tab);
    });
    document.querySelectorAll('.tab-panel').forEach((p) => p.classList.add('hidden'));
    const panel = $(`tab-${tab}`);
    if (panel) panel.classList.remove('hidden');
    if (tab === 'discover') loadHomeRecent();
    if (tab === 'playlists') loadPlaylists();
    if (tab === 'search') renderSearchBrowse();
    if (tab === 'speaker') {
      loadSpeakerStatus();
      loadSpeakerHistory();
    }
  }
  document.querySelectorAll('.tab-btn, .side-nav-btn').forEach((btn) => {
    btn.onclick = () => switchTab(btn.dataset.tab);
  });

  $('btn-refresh-login-qr').onclick = startLoginQR;

  // 共用输入框回车直接尝试以 admin 账户密码登录
  $('login-code-form').onsubmit = async (e) => {
    e.preventDefault();
    const val = ($('login-code-input').value || '').trim();
    if (!val) return;
    $('login-error').textContent = '';
    const needGate = state.authConfig.invite_code_required && !state.authConfig.invite_gate_passed;
    if (needGate) {
      try {
        const vr = await fetch('/api/v1/auth/invite/verify', {
          method: 'POST',
          credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ code: val, remember: $('login-remember').checked }),
        });
        if (vr.ok) {
          state.authConfig.invite_gate_passed = true;
          $('login-code-input').value = '';
          $('login-code-input').placeholder = '管理员密码（回车登录）';
          $('login-wy-pane').classList.remove('hidden');
          startLoginQR();
          return;
        }
        if (vr.status === 429) {
          const d429 = await vr.json().catch(() => ({}));
          $('login-error').textContent = d429.error || '尝试过于频繁';
          return;
        }
      } catch (_) {}
    }
    try {
      const res = await fetch('/api/v1/auth/login', {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ username: 'admin', password: val }),
      });
      const d = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(needGate ? '邀请码或管理员密码错误' : (d.error || '管理员密码错误'));
      stopLoginQRPoll();
      state.user = d.user;
      state.streamToken = d.stream_token || '';
      $('login-code-input').value = '';
      showApp();
    } catch (err) {
      $('login-error').textContent = err.message;
    }
  };

  $('login-cookie-form').onsubmit = async (e) => {
    e.preventDefault();
    $('login-error').textContent = '';
    try {
      const res = await fetch('/api/v1/auth/netease/cookie', {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          cookie: $('login-wy-cookie').value.trim(),
          invite_code: ($('login-code-input').value || '').trim(),
        }),
      });
      const d = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(d.error || 'Cookie 登录失败');
      stopLoginQRPoll();
      state.user = d.user;
      state.streamToken = d.stream_token || '';
      state.wyBinding = d.binding || null;
      toast(d.is_new_user ? '🎉 已通过网易云 Cookie 初始化账户' : '🎉 网易云 Cookie 登录成功');
      showApp();
    } catch (err) {
      $('login-error').textContent = err.message;
    }
  };

  const openAccountModal = () => {
    if (!state.user) return;
    $('profile-display-name').value = state.user.display_name || '';
    $('profile-voiceprint-name').value = state.user.voiceprint_name || '';
    $('profile-is-child').checked = !!state.user.is_child;
    $('profile-modal').classList.remove('hidden');
  };
  $('btn-account').onclick = openAccountModal;
  $('sidebar-user-btn').onclick = openAccountModal;
  $('btn-close-profile').onclick = () => $('profile-modal').classList.add('hidden');
  $('profile-form').onsubmit = async (e) => {
    e.preventDefault();
    try {
      const d = await api('/api/v1/auth/me', {
        method: 'PATCH',
        body: JSON.stringify({
          display_name: $('profile-display-name').value.trim(),
          voiceprint_name: $('profile-voiceprint-name').value.trim(),
          is_child: $('profile-is-child').checked,
        }),
      });
      state.user = d.user;
      renderUserBadge();
      renderSearchBrowse();
      $('profile-modal').classList.add('hidden');
      toast(state.user.is_child ? '已切换至儿童模式 🧸' : '个人资料已保存');
      loadDiscover('全部');
    } catch (err) {
      toast(err.message);
    }
  };

  $('btn-logout').onclick = async () => {
    if (!confirm('确定要退出当前账号吗？退出后需要重新登录。')) return;
    $('profile-modal').classList.add('hidden');
    await fetch('/api/v1/auth/logout', { method: 'POST', credentials: 'same-origin' });
    state.user = null;
    state.streamToken = '';
    $('btn-open-admin').classList.add('hidden');
    showLogin();
  };

  // --- Admin Panel (admin role only) ---
  function switchAdminTab(tab) {
    ['cfg', 'tts', 'users', 'pwd'].forEach((t) => {
      $(`adm-pane-${t}`).classList.toggle('hidden', t !== tab);
      $(`adm-tab-${t}`).classList.toggle('primary', t === tab);
    });
    if (tab === 'cfg') loadAdminConfig();
    if (tab === 'users') loadAdminUsers();
  }

  async function loadAdminConfig() {
    $('adm-cfg-msg').textContent = '';
    try {
      const d = await api('/admin/api/config');
      $('adm-cfg-path').textContent = `配置文件：${d.path || 'config.yaml'}`;
      $('adm-cfg-text').value = d.content || '';
    } catch (e) {
      $('adm-cfg-msg').textContent = '读取失败: ' + e.message;
    }
  }

  async function loadAdminUsers() {
    const box = $('adm-users-list');
    box.innerHTML = '<div class="card muted small">加载成员列表...</div>';
    try {
      const d = await api('/api/v1/admin/users');
      const users = d.users || [];
      box.innerHTML = '';
      users.forEach((u) => {
        const row = document.createElement('div');
        row.className = 'track-row';
        const wy = u.wy_uid ? `网易云: ${esc(u.wy_nickname)} (${esc(u.wy_uid)})` : '未绑定网易云';
        const badge = u.role === 'admin' ? '<span class="badge">管理员/公共</span>' : '<span class="badge">成员</span>';
        const childBadge = u.is_child ? ' <span class="badge">🧸儿童</span>' : '';
        row.innerHTML = `
          <div class="track-meta">
            <div class="track-name">${esc(u.display_name)} (${esc(u.username)}) ${badge}${childBadge}</div>
            <div class="track-sub">${wy} · 声纹: ${esc(u.voiceprint_name || '未设置')}</div>
          </div>
          <div class="track-actions">
            <button class="btn small" data-edit-u="${u.id}">编辑</button>
          </div>
        `;
        row.querySelector('[data-edit-u]').onclick = async () => {
          const dn = prompt(`修改「${u.username}」显示名：`, u.display_name || '');
          if (dn === null) return;
          const vp = prompt(`修改「${u.username}」小爱声纹昵称（留空取消）：`, u.voiceprint_name || '');
          if (vp === null) return;
          const isChild = confirm(`是否为「${u.username}」开启儿童模式？（确定=开启，取消=关闭）`);
          try {
            await api(`/api/v1/admin/users/${u.id}`, {
              method: 'PATCH',
              body: JSON.stringify({ display_name: dn.trim(), voiceprint_name: vp.trim(), role: u.role, is_child: isChild }),
            });
            toast('已更新成员信息');
            loadAdminUsers();
          } catch (e) { toast(e.message); }
        };
        box.appendChild(row);
      });
    } catch (e) {
      box.innerHTML = `<div class="card error-text">${esc(e.message)}</div>`;
    }
  }

  $('btn-open-admin').onclick = () => {
    $('profile-modal').classList.add('hidden');
    $('admin-modal').classList.remove('hidden');
    switchAdminTab('cfg');
  };
  $('btn-close-admin').onclick = () => $('admin-modal').classList.add('hidden');
  $('adm-tab-cfg').onclick = () => switchAdminTab('cfg');
  $('adm-tab-tts').onclick = () => switchAdminTab('tts');
  $('adm-tab-users').onclick = () => switchAdminTab('users');
  $('adm-tab-pwd').onclick = () => switchAdminTab('pwd');
  $('btn-adm-reload-cfg').onclick = loadAdminConfig;

  $('btn-adm-save-cfg').onclick = async () => {
    $('adm-cfg-msg').textContent = '正在保存...';
    try {
      const d = await api('/admin/api/config', {
        method: 'PUT',
        body: JSON.stringify({ content: $('adm-cfg-text').value }),
      });
      $('adm-cfg-msg').textContent = '✅ ' + (d.message || '配置已保存') + (d.restart_required ? '（部分配置需重启服务后生效）' : '');
      toast('配置已保存');
    } catch (e) {
      $('adm-cfg-msg').textContent = '❌ 保存失败: ' + e.message;
    }
  };

  $('btn-adm-send-tts').onclick = async () => {
    const text = $('adm-tts-text').value.trim();
    if (!text) return toast('请输入要播报的文字');
    $('adm-tts-msg').textContent = '正在发送播报...';
    try {
      const d = await api('/admin/api/tts', { method: 'POST', body: JSON.stringify({ text }) });
      $('adm-tts-msg').textContent = '✅ ' + (d.message || '已发送');
    } catch (e) {
      $('adm-tts-msg').textContent = '❌ ' + e.message;
    }
  };

  $('adm-pwd-form').onsubmit = async (e) => {
    e.preventDefault();
    $('adm-pwd-msg').textContent = '';
    try {
      await api('/api/v1/auth/password', {
        method: 'POST',
        body: JSON.stringify({
          old_password: $('adm-old-pwd').value,
          new_password: $('adm-new-pwd').value,
        }),
      });
      $('adm-old-pwd').value = '';
      $('adm-new-pwd').value = '';
      $('adm-pwd-msg').textContent = '✅ 密码已更新并持久化在 SQLite 中';
      toast('密码已修改');
    } catch (err) {
      $('adm-pwd-msg').textContent = '❌ ' + err.message;
    }
  };

  // Boot
  api('/api/v1/auth/me')
    .then((d) => { state.user = d.user; state.streamToken = d.stream_token || ''; showApp(); })
    .catch(() => showLogin());
})();
