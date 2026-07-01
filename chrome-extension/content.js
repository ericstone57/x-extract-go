/**
 * X-Extract Downloader — content script for x.com / twitter.com
 *
 * Injects a download button into tweet action bars and media popups.
 * - Image-only posts → Eagle local API (http://localhost:41595)
 * - Video / mixed posts → x-extract-cli API (http://localhost:9091)
 */

const API_URL = 'http://localhost:9091/api/v1/downloads';
const EAGLE_NAME_MAX_BYTES = 180;

// ─── SVG icons ────────────────────────────────────────────────────────────────

const ICON_DOWNLOAD = `
  <svg viewBox="0 0 24 24" width="1.25em" height="1.25em" fill="none"
       stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
    <path d="M12 4v10"/>
    <path d="m7.5 9.5 4.5 4.5 4.5-4.5"/>
    <path d="M5 17.5v1.75c0 .41.34.75.75.75h12.5c.41 0 .75-.34.75-.75V17.5"/>
  </svg>`;

const ICON_SPINNER = `
  <svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor" class="xe-spin">
    <path d="M12 2a10 10 0 1 0 10 10A10 10 0 0 0 12 2zm0 18a8 8 0 1 1 8-8 8 8 0 0 1-8 8z"
          opacity=".3"/>
    <path d="M12 2a10 10 0 0 1 10 10h-2a8 8 0 0 0-8-8z"/>
  </svg>`;

const ICON_OK = `
  <svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor">
    <path d="M9 16.17L4.83 12l-1.42 1.41L9 19 21 7l-1.41-1.41L9 16.17z"/>
  </svg>`;

const ICON_ERR = `
  <svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor">
    <path d="M12 2C6.48 2 2 6.48 2 12s4.48 10 10 10 10-4.48 10-10S17.52 2 12 2zm1
             15h-2v-2h2v2zm0-4h-2V7h2v6z"/>
  </svg>`;

function getUtf8ByteLength(value) {
  if (typeof TextEncoder !== 'undefined') {
    return new TextEncoder().encode(value).length;
  }
  return encodeURIComponent(value).replace(/%[0-9A-F]{2}/gi, 'x').length;
}

function truncateUtf8(value, maxBytes) {
  if (getUtf8ByteLength(value) <= maxBytes) return value;

  const suffix = '...';
  const suffixBytes = getUtf8ByteLength(suffix);
  let result = '';
  let bytes = 0;

  for (const char of value) {
    const charBytes = getUtf8ByteLength(char);
    if (bytes + charBytes + suffixBytes > maxBytes) break;
    result += char;
    bytes += charBytes;
  }

  return result.trimEnd() + suffix;
}

function toSafeEagleName(value, fallback) {
  const cleaned = (value || fallback || 'Untitled')
    .replace(/[\\/:*?"<>|\x00-\x1F]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
    .replace(/[. ]+$/g, '');

  return truncateUtf8(cleaned || fallback || 'Untitled', EAGLE_NAME_MAX_BYTES);
}

// ─── Styles (injected once) ────────────────────────────────────────────────────

function injectStyles() {
  if (document.getElementById('xe-styles')) return;
  const style = document.createElement('style');
  style.id = 'xe-styles';
  style.textContent = `
    .xe-btn {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      background: none;
      border: none;
      cursor: pointer;
      padding: 0;
      margin: 0;
      color: rgb(113, 118, 123);
      border-radius: 9999px;
      transition: color .15s, background .15s;
      position: relative;
      width: 34px;
      height: 34px;
    }
    .xe-btn:hover {
      color: rgb(29, 155, 240);
      background: rgba(29, 155, 240, .1);
    }
    .xe-btn.xe-ok {
      color: rgb(0, 186, 124);
    }
    .xe-btn.xe-err {
      color: rgb(249, 24, 128);
    }
    .xe-btn .xe-tooltip {
      display: none;
      position: absolute;
      bottom: calc(100% + 6px);
      left: 50%;
      transform: translateX(-50%);
      background: rgba(0,0,0,.85);
      color: #fff;
      font-size: 11px;
      white-space: nowrap;
      padding: 3px 7px;
      border-radius: 4px;
      pointer-events: none;
      z-index: 9999;
    }
    .xe-btn:hover .xe-tooltip {
      display: block;
    }
    @keyframes xe-spin-anim {
      to { transform: rotate(360deg); }
    }
    .xe-spin {
      animation: xe-spin-anim .7s linear infinite;
    }
    .xe-action-wrapper {
      display: inline-flex;
      align-items: center;
      justify-content: center;
    }
  `;
  document.head.appendChild(style);
}

// ─── URL extraction ────────────────────────────────────────────────────────────

function normalizeTweetUrl(href) {
  if (!href) return null;

  try {
    const url = new URL(href, window.location.origin);
    const match = url.pathname.match(/^\/([^/?#]+)\/status\/(\d+)/);
    return match ? `https://x.com/${match[1]}/status/${match[2]}` : null;
  } catch {
    const match = href.match(/\/([^/?#]+)\/status\/(\d+)/);
    return match ? `https://x.com/${match[1]}/status/${match[2]}` : null;
  }
}

function getTweetId(tweetUrl) {
  const match = (tweetUrl || '').match(/\/status\/(\d+)/);
  return match ? match[1] : null;
}

/** Given a tweet <article>, return the canonical status URL or null. */
function getTweetUrl(article) {
  // The timestamp <time> element is wrapped in a permalink <a>
  const timeEl = article.querySelector('time');
  const timeLink = timeEl ? timeEl.closest('a') : null;
  const timeUrl = normalizeTweetUrl(timeLink && timeLink.getAttribute('href'));
  if (timeUrl) return timeUrl;

  const statusLink = article.querySelector('a[href*="/status/"]');
  return normalizeTweetUrl(statusLink && statusLink.getAttribute('href'));
}

function getTweetUrlFromLocation() {
  return normalizeTweetUrl(window.location.href);
}

function findArticleForTweetUrl(tweetUrl) {
  const tweetId = getTweetId(tweetUrl);
  if (!tweetId) return null;

  const articles = document.querySelectorAll('article[data-testid="tweet"], article');
  return Array.from(articles).find(article =>
    article.querySelector(`a[href*="/status/${tweetId}"]`)
  ) || null;
}

// ─── Image-only detection ─────────────────────────────────────────────────────

function getTweetImages(article) {
  const images = article.querySelectorAll(
    '[data-testid="tweetPhoto"] img, img[src*="pbs.twimg.com/media/"]'
  );
  const seen = new Set();

  return Array.from(images).filter(img => {
    const url = getOriginalImageUrl(img);
    if (!url || seen.has(url)) return false;
    seen.add(url);
    return true;
  });
}

/** Returns true when the tweet contains images and no video/GIF. */
function isImageOnlyTweet(article) {
  const hasVideo = article.querySelector(
    '[data-testid="videoPlayer"], [data-testid="videoComponent"], video'
  );
  const hasPhoto = article.querySelector(
    '[data-testid="tweetPhoto"], img[src*="pbs.twimg.com/media/"]'
  );
  return !hasVideo && !!hasPhoto;
}

// ─── Metadata extraction (ported from tampermonkey/x.com.js) ─────────────────

function getAuthorInfo(article) {
  const userNameDiv = article.querySelector('div[data-testid="User-Name"]');
  if (!userNameDiv) return { displayName: '', handle: '' };
  let displayName = '', handle = '';
  const spans = userNameDiv.querySelectorAll('span');
  for (const s of spans) {
    const t = s.textContent.trim();
    if (!t) continue;
    if (t.startsWith('@') && !handle) { handle = t; }
    else if (!displayName && !t.startsWith('@') && t !== '·' && !t.match(/^\d/)) { displayName = t; }
  }
  return { displayName, handle };
}

function getTweetText(article) {
  const el = article.querySelector('div[data-testid="tweetText"]');
  return el ? el.innerText.trim() : '';
}

function getHashtags(article) {
  const el = article.querySelector('div[data-testid="tweetText"]');
  if (!el) return [];
  const tags = new Set();
  el.querySelectorAll('a[href*="/hashtag/"]').forEach(a => {
    const m = (a.getAttribute('href') || '').match(/\/hashtag\/([^?/]+)/);
    if (m) tags.add(m[1]);
  });
  const re = /#([\w一-鿿぀-ゟ゠-ヿ]+)/g;
  let m;
  while ((m = re.exec(el.innerText || '')) !== null) tags.add(m[1]);
  return [...tags];
}

function getPostTime(article) {
  const timeEl = article.querySelector('time');
  return timeEl ? (timeEl.getAttribute('datetime') || timeEl.textContent.trim()) : '';
}

function getMetrics(article) {
  const metrics = {};
  article.querySelectorAll('div[role="group"] button[data-testid]').forEach(btn => {
    const id = btn.getAttribute('data-testid') || '';
    const num = btn.textContent.trim().replace(/[^0-9.KkMm]/g, '');
    if (id.includes('reply'))    metrics.replies   = num || '0';
    if (id.includes('retweet'))  metrics.retweets  = num || '0';
    if (id.includes('like'))     metrics.likes     = num || '0';
    if (id.includes('bookmark')) metrics.bookmarks = num || '0';
    if (id.includes('views'))    metrics.views     = num || '0';
  });
  return metrics;
}

function getQuotedContent(article) {
  const el = article.querySelector('div[data-testid="quoteTweet"] div[data-testid="tweetText"]');
  return el ? el.innerText.trim() : '';
}

function getOriginalImageUrl(img) {
  const src = img.src || '';
  if (!src.includes('pbs.twimg.com/media/')) return src;
  try {
    const url = new URL(src);
    url.searchParams.set('name', 'orig');
    url.searchParams.set('format', url.searchParams.get('format') || 'jpg');
    return url.toString();
  } catch {
    return src.replace(/name=\w+/, 'name=orig');
  }
}

/**
 * Builds the Eagle item objects for each image in the tweet,
 * enriched with author, text, hashtags, date, and metrics.
 */
function buildEagleItems(article, tweetUrl) {
  const imgs = getTweetImages(article);
  if (imgs.length === 0) return [];

  const { displayName, handle } = getAuthorInfo(article);
  const tweetText = getTweetText(article);
  const hashtags  = getHashtags(article);
  const quoted    = getQuotedContent(article);

  // name: "DisplayName @handle - first 80 chars of text"
  const snippet = tweetText.length > 80 ? tweetText.slice(0, 80) + '…' : tweetText;
  const nameParts = [];
  if (displayName) nameParts.push(displayName);
  if (handle)      nameParts.push(handle);
  if (snippet)     nameParts.push('- ' + snippet);
  const name = toSafeEagleName(nameParts.join(' '), tweetUrl);

  // tags: handle (without @) + hashtags + platform
  const tags = ['x.com'];
  if (handle) tags.push(handle.replace('@', ''));
  hashtags.forEach(h => tags.push(h));

  // annotation: post text + quoted tweet only
  const lines = [];
  if (tweetText) lines.push(tweetText);
  if (quoted) {
    if (tweetText) lines.push('');
    lines.push('--- Quoted Post ---', quoted);
  }
  const annotation = lines.join('\n');

  return Array.from(imgs).map(img => ({
    url:        getOriginalImageUrl(img),
    name,
    website:    tweetUrl,
    tags,
    annotation,
  })).filter(item => item.url);
}

// ─── API calls ────────────────────────────────────────────────────────────────

async function addDownload(url) {
  const resp = await fetch(API_URL, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ url }),
  });
  if (!resp.ok) {
    const body = await resp.json().catch(() => ({}));
    throw new Error(body.error || `HTTP ${resp.status}`);
  }
  return resp.json();
}

function saveToEagle(items) {
  return new Promise((resolve, reject) => {
    chrome.runtime.sendMessage({ type: 'saveToEagle', items }, (response) => {
      if (chrome.runtime.lastError) {
        reject(new Error(chrome.runtime.lastError.message));
      } else if (response && response.ok) {
        resolve(response.data);
      } else {
        reject(new Error((response && response.error) || 'Eagle error'));
      }
    });
  });
}

// ─── Button ───────────────────────────────────────────────────────────────────

function createButton(tweetUrl, article) {
  const btn = document.createElement('button');
  btn.className = 'xe-btn';
  btn.setAttribute('aria-label', 'Download with X-Extract');
  btn.dataset.xeUrl = tweetUrl;

  const tooltip = document.createElement('span');
  tooltip.className = 'xe-tooltip';

  const defaultLabel = () => isImageOnlyTweet(article) ? 'Save to Eagle' : 'Download';
  tooltip.textContent = defaultLabel();

  btn.innerHTML = ICON_DOWNLOAD;
  btn.appendChild(tooltip);

  btn.addEventListener('click', async (e) => {
    e.preventDefault();
    e.stopPropagation();

    // --- loading ---
    btn.innerHTML = ICON_SPINNER;
    btn.appendChild(tooltip);
    btn.disabled = true;
    tooltip.textContent = 'Adding…';

    try {
      if (isImageOnlyTweet(article)) {
        const items = buildEagleItems(article, tweetUrl);
        if (items.length === 0) throw new Error('No images found');
        await saveToEagle(items);
      } else {
        await addDownload(tweetUrl);
      }

      // --- success ---
      btn.innerHTML = ICON_OK;
      btn.appendChild(tooltip);
      btn.classList.add('xe-ok');
      tooltip.textContent = 'Added!';

      setTimeout(() => {
        btn.innerHTML = ICON_DOWNLOAD;
        btn.appendChild(tooltip);
        btn.classList.remove('xe-ok');
        btn.disabled = false;
        tooltip.textContent = defaultLabel();
      }, 2500);
    } catch (err) {
      // --- error ---
      btn.innerHTML = ICON_ERR;
      btn.appendChild(tooltip);
      btn.classList.add('xe-err');

      const msg = err.message.includes('Failed to fetch')
        ? 'Server offline'
        : err.message;
      tooltip.textContent = msg;

      // Keep tooltip visible on error without hover
      tooltip.style.display = 'block';

      setTimeout(() => {
        btn.innerHTML = ICON_DOWNLOAD;
        btn.appendChild(tooltip);
        btn.classList.remove('xe-err');
        btn.disabled = false;
        tooltip.textContent = defaultLabel();
        tooltip.style.display = '';
      }, 3000);
    }
  });

  return btn;
}

// ─── Injection ────────────────────────────────────────────────────────────────

/**
 * Injects the download button into a tweet article's action bar.
 * Safe to call multiple times — skips articles that already have a button.
 */
function findActionGroup(scope) {
  // X.com renders action buttons inside a <div role="group">
  // There are typically two: the main actions row and an accessibility group.
  // We want the one that contains the reply/retweet/like buttons.
  const groups = scope.querySelectorAll('[role="group"]');
  return Array.from(groups).find(g =>
    g.querySelector('[data-testid="reply"], [data-testid="retweet"], [data-testid="like"]')
  );
}

function appendButtonToActionGroup(actionGroup, url, article) {
  const hasButtonForUrl = Array
    .from(actionGroup.querySelectorAll('.xe-btn'))
    .some(btn => btn.dataset.xeUrl === url);
  if (hasButtonForUrl) return false;

  const wrapper = document.createElement('div');
  wrapper.className = 'xe-action-wrapper';
  wrapper.appendChild(createButton(url, article));
  actionGroup.appendChild(wrapper);
  return true;
}

function injectButton(article) {
  const url = getTweetUrl(article);
  if (!url) return;

  const actionGroup = findActionGroup(article);
  if (!actionGroup) return;

  appendButtonToActionGroup(actionGroup, url, article);
}

function getPopupArticle(layer, tweetUrl) {
  const article = layer.querySelector('article[data-testid="tweet"], article');
  if (article) return article;

  const matchingArticle = findArticleForTweetUrl(tweetUrl);
  if (matchingArticle) return matchingArticle;

  const hasTweetContext = layer.querySelector(
    'div[data-testid="User-Name"], div[data-testid="tweetText"]'
  );
  return hasTweetContext ? layer : null;
}

function isVisiblePopupLayer(layer) {
  const rect = layer.getBoundingClientRect();
  return rect.width > 0 && rect.height > 0;
}

function injectPopupButton(layer) {
  if (!isVisiblePopupLayer(layer)) return;
  if (!layer.querySelector('img[src*="pbs.twimg.com/media/"], video')) return;

  const localArticle = layer.querySelector('article[data-testid="tweet"], article');
  const url = (localArticle && getTweetUrl(localArticle)) || getTweetUrlFromLocation();
  if (!url) return;

  const article = getPopupArticle(layer, url) || layer;
  const actionGroup = (localArticle && findActionGroup(localArticle)) || findActionGroup(layer);
  if (!actionGroup) return;

  appendButtonToActionGroup(actionGroup, url, article);
}

function injectPopupButtons() {
  const layers = Array
    .from(document.querySelectorAll('[aria-modal="true"], [data-testid="swipe-to-dismiss"], [role="dialog"]'))
    .filter(isVisiblePopupLayer);
  const topLayers = layers.filter(layer =>
    !layers.some(other => other !== layer && other.contains(layer))
  );

  topLayers.forEach(injectPopupButton);
}

function injectAll() {
  document.querySelectorAll('article[data-testid="tweet"]').forEach(injectButton);
  injectPopupButtons();
}

// ─── Bootstrap ────────────────────────────────────────────────────────────────

injectStyles();
injectAll();

// X.com is a SPA — new tweets load dynamically; watch the DOM for changes.
const observer = new MutationObserver(() => injectAll());
observer.observe(document.body, { childList: true, subtree: true });
