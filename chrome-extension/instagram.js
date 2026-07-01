/**
 * X-Extract Downloader — content script for www.instagram.com
 *
 * Injects a download button into every post's action bar (feed, profile grid,
 * reels, and individual post/reel pages).
 * - Image-only posts -> Eagle local API (via background.js)
 * - Video / mixed posts -> x-extract-go API
 */

const API_URL = 'http://localhost:9091/api/v1/downloads';
const MARKER  = 'xei-btn';   // class used to detect already-injected buttons
const EAGLE_NAME_MAX_BYTES = 180;

// ─── SVG icons ─────────────────────────────────────────────────────────────────

const ICON_DOWNLOAD = `
  <svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor">
    <path d="M12 16l-5-5h3V4h4v7h3l-5 5zm-7 2h14v2H5v-2z"/>
  </svg>`;

const ICON_SPINNER = `
  <svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor" class="xei-spin">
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

// ─── Styles ─────────────────────────────────────────────────────────────────────

function injectStyles() {
  if (document.getElementById('xei-styles')) return;
  const style = document.createElement('style');
  style.id = 'xei-styles';
  style.textContent = `
    .xei-btn {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      flex: 0 0 auto;
      background: none;
      border: none;
      cursor: pointer;
      padding: 8px;
      width: 40px;
      height: 40px;
      box-sizing: border-box;
      margin: 0;
      color: inherit;
      border-radius: 9999px;
      transition: opacity .15s;
      position: relative;
    }
    .xei-btn:hover { opacity: 0.6; }
    .xei-btn.xei-ok  { color: #00ba7c !important; }
    .xei-btn.xei-err { color: #ed4956 !important; }
    .xei-btn .xei-tooltip {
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
    .xei-btn:hover .xei-tooltip { display: block; }
    @keyframes xei-spin-anim { to { transform: rotate(360deg); } }
    .xei-spin { animation: xei-spin-anim .7s linear infinite; }

    /*
     * Prevent the action-bar from wrapping once our button is injected.
     * We target every descendant of the <section> so we hit the actual
     * flex container regardless of how deeply nested it is.
     * :has() is Chrome 105+ — always fine in a Chrome extension.
     * This <style> tag persists through React re-renders, unlike inline styles.
     */
    article:has(.xei-btn) section,
    article:has(.xei-btn) section > div,
    article:has(.xei-btn) section > div > div {
      flex-wrap: nowrap !important;
    }
  `;
  document.head.appendChild(style);
}

// ─── URL extraction ─────────────────────────────────────────────────────────────

const INSTAGRAM_ORIGIN = 'https://www.instagram.com';
const POST_PATH_RE = /^\/(?:[A-Za-z0-9._]+\/)?(p|reel|reels|tv)\/([\w-]+)\/?$/;

function normalizeInstagramPostUrl(input) {
  try {
    const url = new URL(input, INSTAGRAM_ORIGIN);
    if (!/(^|\.)instagram\.com$/.test(url.hostname)) return null;

    const match = url.pathname.match(POST_PATH_RE);
    if (!match) return null;

    return `${INSTAGRAM_ORIGIN}/${match[1]}/${match[2]}/`;
  } catch {
    return null;
  }
}

/**
 * Extract the canonical Instagram post/reel URL from an article element.
 *
 * Four strategies (tried in order):
 *   1. window.location — already on a /p/ or /username/p/ page
 *   2. <time> → parent <a href="/p/…"> (most reliable in feed)
 *   3. Any post/reel permalink inside the article
 *   4. window.location on a modal overlay
 */
function getPostUrl(article) {
  // 1. <time> permalink (feed, explore grid detail)
  const timeEl = article.querySelector('time');
  if (timeEl) {
    const link = timeEl.closest('a[href]');
    if (link) {
      const href = link.getAttribute('href');
      const postUrl = normalizeInstagramPostUrl(href);
      if (postUrl) return postUrl;
    }
  }

  // 2. Any <a> whose href is exactly a post or reel path
  for (const a of article.querySelectorAll('a[href]')) {
    const href = a.getAttribute('href');
    const postUrl = normalizeInstagramPostUrl(href);
    if (postUrl) return postUrl;
  }

  // 3. Already on a dedicated post/reel page, or URL changed on modal open.
  return normalizeInstagramPostUrl(window.location.href);
}

function getCurrentPostUrl() {
  return normalizeInstagramPostUrl(window.location.href);
}

function isDetailView() {
  return !!getCurrentPostUrl();
}

// ─── Action bar detection ───────────────────────────────────────────────────────

/**
 * Find the flex-row element that IS the action bar, and the wrapper element
 * inside it that contains the Save/Bookmark button.
 *
 * Instagram's structure (simplified):
 *
 *   <section>
 *     <div>                            ← flexRow
 *       <div>                          ← actionGroup (Like, comment, share)
 *         <span><button Like/></span>
 *         <span>...</span>
 *       </div>
 *       <div style="margin-left:auto"> ← saveWrapper
 *         <button aria-label="Save"/>
 *       </div>
 *     </div>
 *   </section>
 *
 * We anchor on the Like button, walk UP until we reach an ancestor that ALSO
 * contains the Save button — that ancestor is the flex row.  Then we find
 * Save's direct-child-of-flexRow wrapper and its previous sibling action group.
 *
 * Returns { flexRow, actionGroup, saveWrapper } or null.
 */
function findActionBar(article) {
  const LIKE_SEL = '[aria-label="Like"], [aria-label="Unlike"], [aria-label="like"], [aria-label="unlike"]';
  const SAVE_SEL = '[aria-label="Save"], [aria-label="Remove"], [aria-label="save"], [aria-label="remove"]';

  const likeEl = article.querySelector(LIKE_SEL);
  if (likeEl) {
    // Walk up from the Like button until the element also contains the Save button
    let flexRow = likeEl.parentElement;
    while (flexRow && flexRow !== article) {
      if (flexRow.querySelector(SAVE_SEL)) break;
      flexRow = flexRow.parentElement;
    }
    if (flexRow && flexRow !== article) {
      return buildActionBarFromFlexRow(flexRow, SAVE_SEL);
    }
  }

  return findSaveAnchoredActionBar(article);
}

function buildActionBarFromFlexRow(flexRow, saveSelector) {
  const saveEl = flexRow.querySelector(saveSelector);
  if (!saveEl) return null;

  const saveWrapper = getDirectChildContaining(flexRow, saveEl);
  if (!saveWrapper) return null;

  const actionGroup = saveWrapper ? saveWrapper.previousElementSibling : null;
  return { flexRow, actionGroup: actionGroup || null, saveWrapper: saveWrapper || null };
}

function getDirectChildContaining(parent, child) {
  let node = child;
  while (node && node.parentElement !== parent) {
    node = node.parentElement;
  }
  return node || null;
}

function findSaveAnchoredActionBar(container) {
  const SAVE_SEL = '[aria-label="Save"], [aria-label="Remove"], [aria-label="save"], [aria-label="remove"]';
  const ACTION_SEL = [
    '[aria-label="Like"]',
    '[aria-label="Unlike"]',
    '[aria-label="Comment"]',
    '[aria-label="Share"]',
    '[aria-label="like"]',
    '[aria-label="unlike"]',
    '[aria-label="comment"]',
    '[aria-label="share"]',
  ].join(',');

  const saveEl = container.querySelector(SAVE_SEL);
  if (!saveEl) return null;

  let flexRow = saveEl.parentElement;
  while (flexRow && flexRow !== container && flexRow !== document.body) {
    const section = flexRow.closest('section');
    const hasSave = flexRow.querySelector(SAVE_SEL);
    const hasOtherAction = flexRow.querySelector(ACTION_SEL);
    const saveWrapper = getDirectChildContaining(flexRow, saveEl);
    const hasSiblingSlots = !!saveWrapper && Array.from(flexRow.children).some((child) => child !== saveWrapper);
    if (section && hasSave && (hasOtherAction || hasSiblingSlots)) {
      return buildActionBarFromFlexRow(flexRow, SAVE_SEL);
    }
    flexRow = flexRow.parentElement;
  }

  return null;
}

function findDetailSaveActionBar(container) {
  return findSaveAnchoredActionBar(container);
}

function actionGroupHasMultipleActions(actionGroup) {
  if (!actionGroup) return false;

  const ACTION_SEL = [
    '[aria-label="Like"]',
    '[aria-label="Unlike"]',
    '[aria-label="Comment"]',
    '[aria-label="Share"]',
    '[aria-label="like"]',
    '[aria-label="unlike"]',
    '[aria-label="comment"]',
    '[aria-label="share"]',
  ].join(',');

  const labels = new Set(
    Array.from(actionGroup.querySelectorAll(ACTION_SEL))
      .map((el) => (el.getAttribute('aria-label') || '').toLowerCase())
      .filter(Boolean)
  );

  return labels.size >= 2 || actionGroup.children.length >= 2;
}

function findNearestMediaScope(actionRow) {
  let node = actionRow;
  while (node && node !== document.body) {
    const hasMedia = hasVisiblePostMedia(node);
    if (hasMedia) return node;
    node = node.parentElement;
  }
  return null;
}

// ─── API call ──────────────────────────────────────────────────────────────────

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

// ─── Image-only detection + Eagle metadata ───────────────────────────────────

function getVisibleMediaImages(article) {
  return Array.from(article.querySelectorAll('img'))
    .filter((img) => {
      const rect = img.getBoundingClientRect();
      const src = img.currentSrc || img.src || '';
      if (!src.includes('cdninstagram.com') && !src.includes('fbcdn.net')) return false;
      return rect.width >= 120 && rect.height >= 120;
    });
}

function isImageOnlyPost(article) {
  if (!article) return false;
  if (getVisibleMediaVideos(article).length > 0) return false;
  return getVisibleMediaImages(article).length > 0;
}

function getVisibleMediaVideos(article) {
  return Array.from(article.querySelectorAll('video'))
    .filter((video) => {
      const rect = video.getBoundingClientRect();
      return rect.width >= 120 && rect.height >= 120;
    });
}

function hasVisiblePostMedia(article) {
  return getVisibleMediaImages(article).length > 0 || getVisibleMediaVideos(article).length > 0;
}

function getAuthorInfo(article, postUrl) {
  let handle = '';
  const profileLink = Array.from(article.querySelectorAll('a[href]'))
    .find((a) => {
      const href = a.getAttribute('href') || '';
      return /^\/[A-Za-z0-9._]+\/?$/.test(href) && (a.textContent || '').trim();
    });

  if (profileLink) {
    handle = (profileLink.getAttribute('href') || '').replace(/^\/|\/$/g, '');
  }

  if (!handle) {
    try {
      const match = new URL(postUrl).pathname.match(/^\/([^/]+)/);
      if (match && !['p', 'reel', 'reels', 'tv'].includes(match[1])) handle = match[1];
    } catch {}
  }

  const displayName = profileLink ? (profileLink.textContent || '').trim() : '';
  return { displayName, handle };
}

function isVisibleElement(el) {
  const rect = el.getBoundingClientRect();
  return rect.width > 0 && rect.height > 0;
}

function cleanMetadataText(el) {
  const clone = el.cloneNode(true);
  clone.querySelectorAll('img, svg, button, [role="button"], time, .xei-btn').forEach((el) => el.remove());
  const lines = (clone.innerText || clone.textContent || '')
    .split('\n')
    .map((line) => line.trim());

  const kept = [];
  for (const line of lines) {
    if (!line) {
      if (kept.length > 0 && kept[kept.length - 1] !== '') kept.push('');
      continue;
    }

    if (/^(Like|Unlike|Comment|Share|Save|Remove|Reply|View replies|Follow|Emoji|Edited|•)$/i.test(line)) continue;
    if (/^View all \d+ comments?$/i.test(line)) continue;
    if (/^\d+(?:\.\d+)?[KkMm]?$/.test(line)) continue;
    if (/^\d+\s*(?:likes?|comments?|shares?)$/i.test(line)) continue;
    if (/^\d+[smhdw]$/i.test(line)) continue;
    if (/^\d+\s*(?:seconds?|minutes?|hours?|days?|weeks?|months?|years?) ago$/i.test(line)) continue;

    kept.push(line);
  }

  while (kept.length > 0 && kept[0] === '') kept.shift();
  while (kept.length > 0 && kept[kept.length - 1] === '') kept.pop();

  return kept
    .join('\n')
    .replace(/\n{3,}/g, '\n\n')
    .trim();
}

function getAuthorAliases(authorInfo) {
  const aliases = new Set();
  if (authorInfo && authorInfo.handle) {
    aliases.add(authorInfo.handle);
    aliases.add(`@${authorInfo.handle}`);
  }
  if (authorInfo && authorInfo.displayName) aliases.add(authorInfo.displayName);
  return aliases;
}

function isCommentHeaderLine(line, authorAliases) {
  if (authorAliases.has(line)) return true;
  if (/^(Edited|•|Follow)$/i.test(line)) return true;
  if (/^\d+[smhdw]$/i.test(line)) return true;
  if (/^\d+\s*(?:seconds?|minutes?|hours?|days?|weeks?|months?|years?) ago$/i.test(line)) return true;
  return false;
}

function stripFirstCommentHeader(text, authorInfo) {
  const authorAliases = getAuthorAliases(authorInfo);
  const lines = (text || '')
    .split('\n')
    .map((line) => line.trim());

  while (lines.length > 0 && (lines[0] === '' || isCommentHeaderLine(lines[0], authorAliases))) {
    lines.shift();
  }
  while (lines.length > 0 && lines[lines.length - 1] === '') lines.pop();

  return lines.join('\n').replace(/\n{3,}/g, '\n\n').trim();
}

function nextNonEmptyLine(lines, start) {
  for (let i = start; i < lines.length; i += 1) {
    if (lines[i]) return lines[i];
  }
  return '';
}

function isLikelyCommentAuthorLine(lines, index) {
  const line = lines[index] || '';
  if (!/^[A-Za-z0-9._]{2,30}$/.test(line)) return false;

  const next = nextNonEmptyLine(lines, index + 1);
  if (!next) return false;

  return isCommentHeaderLine(next, new Set()) || /^(Follow|Reply)$/i.test(next);
}

function isCaptionBoundaryLine(lines, index, hasCaptionText = false) {
  const line = lines[index] || '';
  if (/^(Reply|View replies|View hidden comments|More posts from .+)$/i.test(line)) return true;
  if (/^These comments were hidden/i.test(line)) return true;
  if (/^\d+\s+comments?\s+from\s+Facebook$/i.test(line)) return true;
  if (/^View all \d+ comments?$/i.test(line)) return true;
  if (hasCaptionText && /^[A-Za-z0-9._]{2,30}$/.test(line)) return true;
  return isLikelyCommentAuthorLine(lines, index);
}

function extractFirstCaptionFromText(text, authorInfo) {
  const authorAliases = getAuthorAliases(authorInfo);
  const lines = (text || '')
    .split('\n')
    .map((line) => line.trim());

  const starts = [];
  lines.forEach((line, index) => {
    if (authorAliases.has(line)) starts.push(index);
  });
  starts.push(-1);

  for (const start of starts) {
    let index = start + 1;
    const captionLines = [];

    while (index < lines.length && (lines[index] === '' || isCommentHeaderLine(lines[index], authorAliases))) {
      index += 1;
    }

    for (; index < lines.length; index += 1) {
      const line = lines[index];
      if (!line) {
        if (captionLines.length > 0 && captionLines[captionLines.length - 1] !== '') captionLines.push('');
        continue;
      }
      if (isCaptionBoundaryLine(lines, index, captionLines.some(Boolean))) break;
      captionLines.push(line);
    }

    while (captionLines.length > 0 && captionLines[captionLines.length - 1] === '') captionLines.pop();
    const caption = captionLines.join('\n').replace(/\n{3,}/g, '\n\n').trim();
    if (isUsefulMetadataText(caption)) return caption;
  }

  return '';
}

function linkInstagramHashtags(text) {
  return (text || '').replace(/#([\w\u4e00-\u9fff\u3040-\u309f\u30a0-\u30ff]+)/g, (match, tag) => {
    return `[${match}](${INSTAGRAM_ORIGIN}/explore/tags/${tag}/)`;
  });
}

function isUsefulMetadataText(text) {
  return !!text && text.length > 1 && !/^(Follow|Emoji|Reply)$/i.test(text);
}

function getFirstCommentText(article, authorInfo) {
  const heading = Array.from(article.querySelectorAll('h1'))
    .find((el) => isVisibleElement(el) && isUsefulMetadataText(cleanMetadataText(el)));
  if (heading) return stripFirstCommentHeader(cleanMetadataText(heading), authorInfo);

  const listItems = Array.from(article.querySelectorAll('ul li, [role="listitem"]'))
    .filter(isVisibleElement)
    .sort((a, b) => a.getBoundingClientRect().top - b.getBoundingClientRect().top);

  for (const item of listItems) {
    const text = stripFirstCommentHeader(cleanMetadataText(item), authorInfo);
    if (isUsefulMetadataText(text)) return text;
  }

  const directText = extractFirstCaptionFromText(cleanMetadataText(article), authorInfo);
  if (directText) return directText;

  const commentBlocks = Array.from(article.querySelectorAll('div'))
    .filter((el) => {
      if (!isVisibleElement(el)) return false;
      if (el.querySelector('video, img[src*="cdninstagram.com"], img[src*="fbcdn.net"]')) return false;
      const profileLink = el.querySelector('a[href^="/"]');
      if (!profileLink) return false;
      const text = cleanMetadataText(el);
      const profileText = (profileLink.textContent || '').trim();
      return isUsefulMetadataText(text) && text !== profileText;
    })
    .sort((a, b) => {
      const rectA = a.getBoundingClientRect();
      const rectB = b.getBoundingClientRect();
      return (rectA.top - rectB.top) || ((rectA.width * rectA.height) - (rectB.width * rectB.height));
    });

  return commentBlocks.length > 0 ? stripFirstCommentHeader(cleanMetadataText(commentBlocks[0]), authorInfo) : '';
}

function getPostText(article, authorInfo) {
  const text = getFirstCommentText(article, authorInfo) || stripFirstCommentHeader(cleanMetadataText(article), authorInfo);
  return linkInstagramHashtags(text);
}

function getHashtags(text) {
  const tags = new Set();
  const re = /#([\w一-鿿぀-ゟ゠-ヿ]+)/g;
  let match;
  while ((match = re.exec(text || '')) !== null) {
    tags.add(match[1]);
  }
  return [...tags];
}

function buildEagleTitle(displayName, handle, postUrl) {
  const parts = [];
  if (displayName) parts.push(displayName);
  if (handle && displayName !== handle && displayName !== `@${handle}`) parts.push(`@${handle}`);
  return toSafeEagleName(parts.join(' '), postUrl);
}

function buildEagleMetadata(article, postUrl) {
  const { displayName, handle } = getAuthorInfo(article, postUrl);
  const postText = getPostText(article, { displayName, handle });
  const name = buildEagleTitle(displayName, handle, postUrl);

  const tags = ['instagram'];
  if (handle) tags.push(handle);
  getHashtags(postText).forEach((tag) => tags.push(tag));

  return {
    annotation: postText,
    handle,
    name,
    tags,
    website: postUrl,
  };
}

function applyEagleMetadataAttributes(el, metadata) {
  if (!el || !metadata) return;
  el.setAttribute('eagle-title', metadata.name);
  el.setAttribute('eagle-link', metadata.website);
  el.setAttribute('eagle-tags', metadata.tags.join(','));
  el.setAttribute('eagle-annotation', metadata.annotation);
}

function tryApplyEagleMetadataAttributes(el, article, postUrl) {
  try {
    applyEagleMetadataAttributes(el, buildEagleMetadata(article, postUrl));
  } catch (err) {
    console.warn('[xei] unable to prepare Eagle metadata', err);
  }
}

function buildEagleItems(article, postUrl) {
  const images = getVisibleMediaImages(article);
  if (images.length === 0) return [];

  const metadata = buildEagleMetadata(article, postUrl);

  return images.map((img) => ({
    url: img.currentSrc || img.src,
    name: metadata.name,
    website: metadata.website,
    tags: metadata.tags,
    annotation: metadata.annotation,
  })).filter((item) => item.url);
}

// ─── Button ────────────────────────────────────────────────────────────────────

function createButton(postUrl, article) {
  const btn = document.createElement('button');
  btn.type = 'button';
  btn.className = MARKER;
  btn.setAttribute('aria-label', 'Download with X-Extract');
  btn.dataset.xeiUrl = postUrl;
  btn.setAttribute('eagle-link', postUrl);

  const tooltip = document.createElement('span');
  tooltip.className = 'xei-tooltip';
  const defaultLabel = () => isImageOnlyPost(article) ? 'Save to Eagle' : 'Download';
  tooltip.textContent = defaultLabel();

  btn.innerHTML = ICON_DOWNLOAD;
  btn.appendChild(tooltip);

  btn.addEventListener('click', async (e) => {
    e.preventDefault();
    e.stopPropagation();

    btn.innerHTML = ICON_SPINNER;
    btn.appendChild(tooltip);
    btn.disabled = true;
    tooltip.textContent = 'Adding…';

    try {
      if (isImageOnlyPost(article)) {
        tryApplyEagleMetadataAttributes(btn, article, postUrl);
        const items = buildEagleItems(article, postUrl);
        if (items.length === 0) throw new Error('No images found');
        await saveToEagle(items);
      } else {
        await addDownload(postUrl);
      }

      btn.innerHTML = ICON_OK;
      btn.appendChild(tooltip);
      btn.classList.add('xei-ok');
      tooltip.textContent = 'Added!';

      setTimeout(() => {
        btn.innerHTML = ICON_DOWNLOAD;
        btn.appendChild(tooltip);
        btn.classList.remove('xei-ok');
        btn.disabled = false;
        tooltip.textContent = defaultLabel();
      }, 2500);
    } catch (err) {
      btn.innerHTML = ICON_ERR;
      btn.appendChild(tooltip);
      btn.classList.add('xei-err');

      const msg = err.message.includes('Failed to fetch')
        ? 'Server offline'
        : err.message;
      tooltip.textContent = msg;
      tooltip.style.display = 'block';

      setTimeout(() => {
        btn.innerHTML = ICON_DOWNLOAD;
        btn.appendChild(tooltip);
        btn.classList.remove('xei-err');
        btn.disabled = false;
        tooltip.textContent = defaultLabel();
        tooltip.style.display = '';
      }, 3000);
    }
  });

  return btn;
}

// ─── Injection ─────────────────────────────────────────────────────────────────

function hasInjectedButtonForUrl(url) {
  return !!getInjectedButtonForUrl(url);
}

function getInjectedButtonForUrl(url, root = document) {
  return Array.from(root.querySelectorAll(`.${MARKER}`))
    .find((btn) => btn.dataset.xeiUrl === url) || null;
}

function injectButton(article, forcedUrl = null, mediaScope = article, forcedBar = null, options = {}) {
  const url = forcedUrl || getPostUrl(article);
  if (!url) return;

  // Feed/list posts can be reinjected after React re-renders, but only once per
  // article. Fallback detail containers such as <main> are broader, so they rely
  // on the URL check above instead.
  if (!forcedUrl && article.querySelector(`.${MARKER}`)) return;

  const bar = forcedBar || findActionBar(article);
  if (!bar) return;

  const { flexRow, actionGroup, saveWrapper } = bar;
  const existingButton = getInjectedButtonForUrl(url, flexRow) || getInjectedButtonForUrl(url, article);
  if (existingButton) {
    tryApplyEagleMetadataAttributes(existingButton, mediaScope || article, url);
    return;
  }

  const btn = createButton(url, mediaScope || article);

  // Feed/list posts sometimes group Like/Comment/Share in the element before
  // Save. Detail and modal detail views need parent-level insertion instead.
  if (!isDetailView() && actionGroupHasMultipleActions(actionGroup) && actionGroup !== saveWrapper) {
    actionGroup.appendChild(btn);
  } else if (saveWrapper) {
    flexRow.insertBefore(btn, saveWrapper);
  } else {
    flexRow.appendChild(btn);
  }

  setTimeout(() => {
    tryApplyEagleMetadataAttributes(btn, mediaScope || article, url);
  }, 0);

  console.debug('[xei] injected download button →', url);
}

function injectAll() {
  document.querySelectorAll('article').forEach((article) => {
    try {
      injectButton(article);
    } catch (err) {
      console.warn('[xei] unable to inject Instagram button', err);
    }
  });

  if (!isDetailView()) return;

  const url = getCurrentPostUrl();
  if (!url) return;

  const candidates = [
    document.querySelector('main'),
    document.querySelector('[role="main"]'),
    document.body,
  ].filter(Boolean);

  for (const candidate of candidates) {
    const bar = findDetailSaveActionBar(candidate) || findActionBar(candidate);
    if (!bar) continue;

    const mediaScope = findNearestMediaScope(bar.flexRow) || candidate;
    try {
      injectButton(candidate, url, mediaScope, bar);
    } catch (err) {
      console.warn('[xei] unable to inject Instagram detail button', err);
    }
    break;
  }
}

// ─── Bootstrap ─────────────────────────────────────────────────────────────────

injectStyles();
injectAll();

// Instagram is a SPA — debounce the observer so we don't hammer injectAll
// on every tiny DOM mutation (images loading, etc.)
let debounceTimer = null;
const observer = new MutationObserver(() => {
  clearTimeout(debounceTimer);
  debounceTimer = setTimeout(injectAll, 300);
});
observer.observe(document.body, { childList: true, subtree: true });
