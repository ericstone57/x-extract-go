/**
 * X-Extract Downloader — content script for www.threads.com / threads.com
 *
 * Injects a download button into Threads post action bars.
 * - Image-only posts -> Eagle local API (via background.js)
 * - Video / mixed posts -> x-extract-go API
 */

const API_URL = 'http://localhost:9091/api/v1/downloads';
const MARKER = 'xet-btn';
const EAGLE_NAME_MAX_BYTES = 180;

const ICON_DOWNLOAD = `
  <svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor">
    <path d="M12 16l-5-5h3V4h4v7h3l-5 5zm-7 2h14v2H5v-2z"/>
  </svg>`;

const ICON_SPINNER = `
  <svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor" class="xet-spin">
    <path d="M12 2a10 10 0 1 0 10 10A10 10 0 0 0 12 2zm0 18a8 8 0 1 1 8-8 8 8 0 0 1-8 8z" opacity=".3"/>
    <path d="M12 2a10 10 0 0 1 10 10h-2a8 8 0 0 0-8-8z"/>
  </svg>`;

const ICON_OK = `
  <svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor">
    <path d="M9 16.17L4.83 12l-1.42 1.41L9 19 21 7l-1.41-1.41L9 16.17z"/>
  </svg>`;

const ICON_ERR = `
  <svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor">
    <path d="M12 2C6.48 2 2 6.48 2 12s4.48 10 10 10 10-4.48 10-10S17.52 2 12 2zm1 15h-2v-2h2v2zm0-4h-2V7h2v6z"/>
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

function injectStyles() {
  if (document.getElementById('xet-styles')) return;
  const style = document.createElement('style');
  style.id = 'xet-styles';
  style.textContent = `
    .xet-btn {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      flex: 0 0 auto;
      width: 36px;
      height: 36px;
      padding: 0;
      margin: 0;
      border: 0;
      background: transparent;
      color: currentColor;
      cursor: pointer;
      border-radius: 9999px;
      position: relative;
      opacity: .78;
      transition: opacity .15s, background .15s;
    }
    .xet-btn:hover {
      opacity: 1;
      background: rgba(128, 128, 128, .12);
    }
    .xet-btn.xet-ok { color: #00ba7c !important; }
    .xet-btn.xet-err { color: #ed4956 !important; }
    .xet-btn .xet-tooltip {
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
      z-index: 99999;
    }
    .xet-btn:hover .xet-tooltip { display: block; }
    @keyframes xet-spin-anim { to { transform: rotate(360deg); } }
    .xet-spin { animation: xet-spin-anim .7s linear infinite; }
  `;
  document.head.appendChild(style);
}

function canonicalizeThreadsUrl(rawUrl) {
  try {
    const url = new URL(rawUrl, 'https://www.threads.com');
    const match = url.pathname.match(/^\/(@[^/]+)\/post\/([A-Za-z0-9_-]+)/);
    if (!match) return null;
    return `https://www.threads.com/${match[1]}/post/${match[2]}`;
  } catch {
    return null;
  }
}

function getPostUrlFromLink(link) {
  if (!link) return null;
  return canonicalizeThreadsUrl(link.getAttribute('href') || link.href);
}

function findPostContainer(link) {
  let node = link;
  while (node && node !== document.body) {
    if (findActionBar(node)) return node;
    node = node.parentElement;
  }
  return null;
}

function directChildOf(parent, child) {
  let node = child;
  while (node && node.parentElement !== parent) {
    node = node.parentElement;
  }
  return node || child;
}

function isVisible(el) {
  const rect = el.getBoundingClientRect();
  return rect.width > 0 && rect.height > 0;
}

function commonAncestor(elements) {
  if (elements.length === 0) return null;
  const ancestors = [];
  let node = elements[0];
  while (node) {
    ancestors.push(node);
    node = node.parentElement;
  }

  return ancestors.find((ancestor) => elements.every((el) => ancestor.contains(el))) || null;
}

function findStructuralActionBar(container) {
  const buttons = Array.from(container.querySelectorAll('div[role="button"], button'))
    .filter((button) => {
      if (button.classList.contains(MARKER) || button.closest(`.${MARKER}`)) return false;
      if (!button.querySelector('svg')) return false;
      const rect = button.getBoundingClientRect();
      return rect.width >= 28 && rect.width <= 140 && rect.height >= 28 && rect.height <= 52;
    });

  const rows = [];
  for (const button of buttons) {
    const rect = button.getBoundingClientRect();
    const centerY = rect.top + rect.height / 2;
    let row = rows.find((candidate) => Math.abs(candidate.centerY - centerY) <= 8);
    if (!row) {
      row = { centerY, buttons: [] };
      rows.push(row);
    }
    row.buttons.push(button);
  }

  const actionRow = rows
    .map((row) => ({
      ...row,
      buttons: row.buttons.sort((a, b) => a.getBoundingClientRect().left - b.getBoundingClientRect().left),
    }))
    .filter((row) => row.buttons.length >= 4)
    .sort((a, b) => a.centerY - b.centerY)[0];

  if (!actionRow) return null;

  const row = commonAncestor(actionRow.buttons);
  if (!row || row === container) return null;

  const lastButton = actionRow.buttons[actionRow.buttons.length - 1];
  return { row, shareWrapper: directChildOf(row, lastButton) };
}

function findActionBar(container) {
  if (!container) return null;

  const shareIcon = container.querySelector('svg[aria-label="Share"]');
  if (!shareIcon) return findStructuralActionBar(container);

  let row = shareIcon.parentElement;
  while (row && row !== container) {
    const hasLike = row.querySelector('svg[aria-label="Like"], svg[aria-label="Unlike"]');
    const hasComment = row.querySelector('svg[aria-label="Comment"]');
    const hasRepost = row.querySelector('svg[aria-label="Repost"]');
    if (hasLike && hasComment && hasRepost) {
      return { row, shareWrapper: directChildOf(row, shareIcon) };
    }
    row = row.parentElement;
  }

  return findStructuralActionBar(container);
}

async function addDownload(url) {
  const resp = await fetch(API_URL, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ url, platform: 'threads' }),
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

function getVisibleMediaImages(container) {
  return Array.from(container.querySelectorAll('img'))
    .filter((img) => {
      const rect = img.getBoundingClientRect();
      const src = img.currentSrc || img.src || '';
      if (!src.includes('cdninstagram.com') && !src.includes('fbcdn.net')) return false;
      return rect.width >= 120 && rect.height >= 120;
    });
}

function isImageOnlyThreadPost(container) {
  if (!container) return false;
  if (container.querySelector('video')) return false;
  return getVisibleMediaImages(container).length > 0;
}

function getThreadsAuthorInfo(container, postUrl) {
  let handle = '';
  try {
    const path = new URL(postUrl).pathname;
    const match = path.match(/^\/@([^/]+)\//);
    if (match) handle = match[1];
  } catch {}

  let displayName = '';
  const profileLink = handle
    ? container.querySelector(`a[href="/@${CSS.escape(handle)}"], a[href^="/@${CSS.escape(handle)}?"]`)
    : null;
  if (profileLink) {
    displayName = (profileLink.textContent || '').trim();
  }

  return { displayName, handle };
}

function getThreadText(container) {
  const clone = container.cloneNode(true);
  clone.querySelectorAll('img, svg, button, [role="button"], .xet-btn').forEach((el) => el.remove());
  return (clone.innerText || clone.textContent || '')
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean)
    .filter((line) => !/^\d+[KkMm]?$/.test(line))
    .join('\n')
    .trim();
}

function getThreadsHashtags(text) {
  const tags = new Set();
  const re = /#([\w一-鿿぀-ゟ゠-ヿ]+)/g;
  let match;
  while ((match = re.exec(text || '')) !== null) {
    tags.add(match[1]);
  }
  return [...tags];
}

function buildEagleItems(container, postUrl) {
  const images = getVisibleMediaImages(container);
  if (images.length === 0) return [];

  const { displayName, handle } = getThreadsAuthorInfo(container, postUrl);
  const threadText = getThreadText(container);
  const snippet = threadText.length > 80 ? threadText.slice(0, 80) + '...' : threadText;

  const nameParts = [];
  if (displayName) nameParts.push(displayName);
  if (handle) nameParts.push(`@${handle}`);
  if (snippet) nameParts.push('- ' + snippet);
  const name = toSafeEagleName(nameParts.join(' '), postUrl);

  const tags = ['threads'];
  if (handle) tags.push(handle);
  getThreadsHashtags(threadText).forEach((tag) => tags.push(tag));

  return images.map((img) => ({
    url: img.currentSrc || img.src,
    name,
    website: postUrl,
    tags,
    annotation: threadText,
  })).filter((item) => item.url);
}

function createButton(postUrl, container) {
  const btn = document.createElement('button');
  btn.type = 'button';
  btn.className = MARKER;
  btn.setAttribute('aria-label', 'Download with X-Extract');
  btn.dataset.xetUrl = postUrl;

  const tooltip = document.createElement('span');
  tooltip.className = 'xet-tooltip';
  const defaultLabel = () => isImageOnlyThreadPost(container) ? 'Save to Eagle' : 'Download';
  tooltip.textContent = defaultLabel();

  btn.innerHTML = ICON_DOWNLOAD;
  btn.appendChild(tooltip);

  btn.addEventListener('click', async (e) => {
    e.preventDefault();
    e.stopPropagation();

    btn.innerHTML = ICON_SPINNER;
    btn.appendChild(tooltip);
    btn.disabled = true;
    tooltip.textContent = 'Adding...';

    try {
      if (isImageOnlyThreadPost(container)) {
        const items = buildEagleItems(container, postUrl);
        if (items.length === 0) throw new Error('No images found');
        await saveToEagle(items);
      } else {
        await addDownload(postUrl);
      }

      btn.innerHTML = ICON_OK;
      btn.appendChild(tooltip);
      btn.classList.add('xet-ok');
      tooltip.textContent = 'Added!';

      setTimeout(() => {
        btn.innerHTML = ICON_DOWNLOAD;
        btn.appendChild(tooltip);
        btn.classList.remove('xet-ok');
        btn.disabled = false;
        tooltip.textContent = defaultLabel();
      }, 2500);
    } catch (err) {
      btn.innerHTML = ICON_ERR;
      btn.appendChild(tooltip);
      btn.classList.add('xet-err');
      tooltip.textContent = err.message.includes('Failed to fetch') ? 'Server offline' : err.message;
      tooltip.style.display = 'block';

      setTimeout(() => {
        btn.innerHTML = ICON_DOWNLOAD;
        btn.appendChild(tooltip);
        btn.classList.remove('xet-err');
        btn.disabled = false;
        tooltip.textContent = defaultLabel();
        tooltip.style.display = '';
      }, 3000);
    }
  });

  return btn;
}

function injectForLink(link) {
  const postUrl = getPostUrlFromLink(link);
  if (!postUrl) return;

  if (document.querySelector(`.${MARKER}[data-xet-url="${postUrl}"]`)) return;

  const container = findPostContainer(link);
  const bar = findActionBar(container);
  if (!bar || bar.row.querySelector(`.${MARKER}`)) return;

  const btn = createButton(postUrl, container);
  bar.shareWrapper.insertAdjacentElement('afterend', btn);

  console.debug('[xet] injected download button ->', postUrl);
}

function injectAll() {
  const links = Array.from(document.querySelectorAll('a[href*="/post/"]'));
  const mainPostLinks = links.filter((link) => {
    const rect = link.getBoundingClientRect();
    return rect.width > 0 && rect.height > 0 && rect.top > 50;
  });

  mainPostLinks.forEach(injectForLink);
  links.forEach(injectForLink);

  const currentUrl = canonicalizeThreadsUrl(window.location.href);
  if (!currentUrl) return;
  const currentLink = document.querySelector(`a[href*="/post/${currentUrl.split('/').pop()}"]`);
  if (currentLink) injectForLink(currentLink);
}

injectStyles();
injectAll();

let debounceTimer = null;
const observer = new MutationObserver(() => {
  clearTimeout(debounceTimer);
  debounceTimer = setTimeout(injectAll, 300);
});
observer.observe(document.body, { childList: true, subtree: true });
