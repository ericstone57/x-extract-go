// ==UserScript==
// @name         Eagle Enhancer for X.com
// @namespace    https://github.com/ericstone57
// @version      1.1.1
// @description  Enhance Eagle browser extension media collection from X.com with post content, hashtags, author info, and other metadata
// @author       ericstone57
// @match        https://x.com/*
// @match        https://twitter.com/*
// @grant        none
// @license      MIT
// @run-at       document-idle
// ==/UserScript==

(function () {
    'use strict';

    const EAGLE_NAME_MAX_BYTES = 180;

    // ---------------------------------------------------------------------------
    // Helpers
    // ---------------------------------------------------------------------------

    /** Find the closest ancestor <article> for a given element */
    function closestArticle(el) {
        return el.closest('article[data-testid="tweet"]') || el.closest('article');
    }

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

    /** Extract display name and @handle from an article */
    function getAuthorInfo(article) {
        if (!article) return { displayName: '', handle: '' };

        // The first link inside the user-name area typically holds the display name
        const userNameDiv = article.querySelector('div[data-testid="User-Name"]');
        if (!userNameDiv) return { displayName: '', handle: '' };

        const links = userNameDiv.querySelectorAll('a[role="link"]');
        let displayName = '';
        let handle = '';

        for (const a of links) {
            const href = a.getAttribute('href') || '';
            // Handle link looks like /@username or /username
            if (href.match(/^\/[^/]+$/) && !handle) {
                const spanWithAt = a.querySelector('span');
                if (spanWithAt) {
                    const text = spanWithAt.textContent.trim();
                    if (text.startsWith('@')) {
                        handle = text;
                    } else if (!displayName) {
                        displayName = text;
                    }
                }
            }
        }

        // Fallback: grab the first two distinct text spans
        if (!displayName || !handle) {
            const spans = userNameDiv.querySelectorAll('span');
            for (const s of spans) {
                const t = s.textContent.trim();
                if (!t) continue;
                if (t.startsWith('@') && !handle) {
                    handle = t;
                } else if (!displayName && !t.startsWith('@') && t.length > 0 && t !== '·' && !t.match(/^\d/)) {
                    displayName = t;
                }
            }
        }

        return { displayName, handle };
    }

    /** Extract full tweet text */
    function getTweetText(article) {
        if (!article) return '';
        const textEl = article.querySelector('div[data-testid="tweetText"]');
        if (!textEl) return '';
        return textEl.innerText.trim();
    }

    /** Extract hashtags from tweet text element */
    function getHashtags(article) {
        if (!article) return [];
        const textEl = article.querySelector('div[data-testid="tweetText"]');
        if (!textEl) return [];

        const tags = new Set();

        // Method 1: hashtag links
        const hashLinks = textEl.querySelectorAll('a[href*="/hashtag/"]');
        for (const a of hashLinks) {
            const href = a.getAttribute('href') || '';
            const match = href.match(/\/hashtag\/([^?/]+)/);
            if (match) tags.add(match[1]);
        }

        // Method 2: regex from plain text
        const text = textEl.innerText || '';
        const regex = /#([\w\u4e00-\u9fff\u3040-\u309f\u30a0-\u30ff]+)/g;
        let m;
        while ((m = regex.exec(text)) !== null) {
            tags.add(m[1]);
        }

        return [...tags];
    }

    /** Extract post date/time */
    function getPostTime(article) {
        if (!article) return '';
        const timeEl = article.querySelector('time');
        if (!timeEl) return '';
        return timeEl.getAttribute('datetime') || timeEl.textContent.trim();
    }

    /** Extract the canonical post URL */
    function getPostURL(article) {
        if (!article) return window.location.href;

        // Look for the timestamp link which contains the permanent URL
        const timeEl = article.querySelector('time');
        if (timeEl) {
            const link = timeEl.closest('a');
            if (link) {
                const href = link.getAttribute('href');
                if (href) return 'https://x.com' + href;
            }
        }

        // Fallback: status link pattern
        const statusLinks = article.querySelectorAll('a[href*="/status/"]');
        for (const a of statusLinks) {
            const href = a.getAttribute('href');
            if (href && href.match(/\/status\/\d+$/)) {
                return 'https://x.com' + href;
            }
        }

        return window.location.href;
    }

    /** Extract engagement metrics */
    function getMetrics(article) {
        if (!article) return {};
        const metrics = {};

        const groups = article.querySelectorAll('div[role="group"] button[data-testid]');
        for (const btn of groups) {
            const testId = btn.getAttribute('data-testid') || '';
            const text = btn.textContent.trim();
            // Extract the number from button text
            const num = text.replace(/[^0-9.KkMm]/g, '');
            if (testId.includes('reply')) metrics.replies = num || '0';
            if (testId.includes('retweet')) metrics.retweets = num || '0';
            if (testId.includes('like')) metrics.likes = num || '0';
            if (testId.includes('bookmark')) metrics.bookmarks = num || '0';
            if (testId.includes('views')) metrics.views = num || '0';
        }

        return metrics;
    }

    /** Check if this is a quote tweet and extract quoted content */
    function getQuotedContent(article) {
        if (!article) return '';
        const qtBlock = article.querySelector('div[data-testid="quoteTweet"]');
        if (!qtBlock) return '';

        const textEl = qtBlock.querySelector('div[data-testid="tweetText"]');
        return textEl ? textEl.innerText.trim() : '';
    }

    /** Build the best available image URL (original quality) */
    function getOriginalImageURL(img) {
        const src = img.getAttribute('src') || '';
        if (!src) return '';

        // Twitter/X image URLs: pbs.twimg.com/media/...?format=jpg&name=small
        // We want ?format=jpg&name=orig or ?format=png&name=orig
        if (src.includes('pbs.twimg.com/media/')) {
            try {
                const url = new URL(src);
                const format = url.searchParams.get('format') || 'jpg';
                url.searchParams.set('name', 'orig');
                url.searchParams.set('format', format);
                return url.toString();
            } catch {
                // If URL parsing fails, try regex replacement
                return src.replace(/name=\w+/, 'name=orig');
            }
        }

        return src;
    }

    // ---------------------------------------------------------------------------
    // Core: Annotate media elements with Eagle attributes
    // ---------------------------------------------------------------------------

    function annotateMedia(mediaEl, article) {
        // Skip if already annotated
        if (mediaEl.dataset.eagleEnhanced) return;
        mediaEl.dataset.eagleEnhanced = 'true';

        const { displayName, handle } = getAuthorInfo(article);
        const tweetText = getTweetText(article);
        const hashtags = getHashtags(article);
        const postTime = getPostTime(article);
        const postURL = getPostURL(article);
        const quotedContent = getQuotedContent(article);

        // ---- eagle-title: Author + text snippet ----
        const snippet = tweetText.length > 80 ? tweetText.substring(0, 80) + '...' : tweetText;
        const titleParts = [];
        if (displayName) titleParts.push(displayName);
        if (handle) titleParts.push(handle);
        if (snippet) titleParts.push('- ' + snippet);
        const title = toSafeEagleName(titleParts.join(' '), postURL);
        mediaEl.setAttribute('eagle-title', title);

        // ---- eagle-src: original quality image URL ----
        if (mediaEl.tagName === 'IMG') {
            const origURL = getOriginalImageURL(mediaEl);
            if (origURL) {
                mediaEl.setAttribute('eagle-src', origURL);
            }
        }

        // ---- eagle-link: permanent post URL ----
        mediaEl.setAttribute('eagle-link', postURL);

        // ---- eagle-tags: hashtags + author handle + platform ----
        const tags = [];
        if (handle) tags.push(handle.replace('@', ''));
        for (const h of hashtags) tags.push(h);
        mediaEl.setAttribute('eagle-tags', tags.join(','));

        // ---- eagle-annotation: post text + quoted tweet only ----
        const annotationLines = [];
        if (tweetText) annotationLines.push(tweetText);
        if (quotedContent) {
            if (tweetText) annotationLines.push('');
            annotationLines.push('--- Quoted Post ---');
            annotationLines.push(quotedContent);
        }
        mediaEl.setAttribute('eagle-annotation', annotationLines.join('\n'));
    }

    // ---------------------------------------------------------------------------
    // Process the photo popup/lightbox layer
    // ---------------------------------------------------------------------------

    function processPopupLayer() {
        // X.com photo viewer: a layer with [aria-modal] or the swipe-to-dismiss container
        const layers = document.querySelectorAll(
            '[aria-modal="true"], [data-testid="swipe-to-dismiss"], [role="dialog"]'
        );

        for (const layer of layers) {
            const imgs = layer.querySelectorAll('img[src*="pbs.twimg.com/media/"]');
            if (imgs.length === 0) continue;

            // The popup often includes tweet content in a sidebar or below the image.
            // Try to find an article within the popup first.
            let article = layer.querySelector('article[data-testid="tweet"]') || layer.querySelector('article');

            // If no article inside the popup, try the URL to find the original article
            // on the page behind the popup, or extract from popup's own tweet text area.
            if (!article) {
                // Build a synthetic context from whatever the popup provides
                article = findPopupContext(layer);
            }

            if (!article) continue;

            for (const img of imgs) {
                // Reset enhanced flag so popup images get fresh attributes
                img.removeAttribute('data-eagle-enhanced');
                annotateMedia(img, article);
            }

            // Also handle video elements in the popup
            const videos = layer.querySelectorAll('video');
            for (const video of videos) {
                video.removeAttribute('data-eagle-enhanced');
                annotateMedia(video, article);
            }
        }
    }

    /**
     * When the popup doesn't contain a full <article>, try to locate the
     * source article from the page behind it using the current URL.
     * X.com photo URLs look like: /username/status/1234567890/photo/1
     */
    function findPopupContext(layer) {
        // 1. Check if popup itself has tweet text / user-name divs (common layout)
        const hasUserName = layer.querySelector('div[data-testid="User-Name"]');
        const hasTweetText = layer.querySelector('div[data-testid="tweetText"]');
        if (hasUserName || hasTweetText) {
            // Use the layer itself as a pseudo-article context
            return layer;
        }

        // 2. Parse the current URL to find the status ID, then match it to an
        //    article still rendered in the background.
        const urlMatch = window.location.pathname.match(/\/status\/(\d+)/);
        if (urlMatch) {
            const statusId = urlMatch[1];
            // Find the background article whose permalink contains this status ID
            const allArticles = document.querySelectorAll('article[data-testid="tweet"], article');
            for (const art of allArticles) {
                const timeLink = art.querySelector('a[href*="/status/' + statusId + '"]');
                if (timeLink) return art;
            }
        }

        // 3. Last resort: return the most recently visible article on the page
        const articles = document.querySelectorAll('article[data-testid="tweet"], article');
        if (articles.length > 0) return articles[0];

        return null;
    }

    // ---------------------------------------------------------------------------
    // Process all media within an article
    // ---------------------------------------------------------------------------

    function processArticle(article) {
        // Images in tweet photos
        const photoContainers = article.querySelectorAll('div[data-testid="tweetPhoto"]');
        for (const container of photoContainers) {
            const imgs = container.querySelectorAll('img');
            for (const img of imgs) {
                annotateMedia(img, article);
            }
        }

        // Standalone images (profile pics excluded)
        const allImgs = article.querySelectorAll('img[src*="pbs.twimg.com/media/"]');
        for (const img of allImgs) {
            annotateMedia(img, article);
        }

        // Video posters / thumbnails
        const videos = article.querySelectorAll('video');
        for (const video of videos) {
            // Annotate the video element itself
            annotateMedia(video, article);
            // Also annotate the poster image if visible
            const poster = video.getAttribute('poster');
            if (poster) {
                const parentImgs = video.parentElement
                    ? video.parentElement.querySelectorAll('img')
                    : [];
                for (const img of parentImgs) {
                    annotateMedia(img, article);
                }
            }
        }

        // GIF/animated images - they use a video element with a specific container
        const gifContainers = article.querySelectorAll('div[data-testid="videoPlayer"]');
        for (const container of gifContainers) {
            const mediaEls = container.querySelectorAll('img, video');
            for (const el of mediaEls) {
                annotateMedia(el, article);
            }
        }
    }

    // ---------------------------------------------------------------------------
    // Observer: watch for new tweets appearing in the timeline
    // ---------------------------------------------------------------------------

    function scanPage() {
        const articles = document.querySelectorAll('article[data-testid="tweet"], article');
        for (const article of articles) {
            processArticle(article);
        }

        // Also process the photo popup layer if it's open
        processPopupLayer();
    }

    // Initial scan
    scanPage();

    // Observe DOM mutations for infinite scroll / navigation
    const observer = new MutationObserver((mutations) => {
        let shouldScan = false;
        for (const mutation of mutations) {
            if (mutation.addedNodes.length > 0) {
                shouldScan = true;
                break;
            }
        }
        if (shouldScan) {
            // Debounce to avoid excessive processing
            clearTimeout(observer._timer);
            observer._timer = setTimeout(scanPage, 300);
        }
    });

    observer.observe(document.body, {
        childList: true,
        subtree: true,
    });

    // Watch for popup/lightbox layer appearing (uses a separate short debounce)
    const popupObserver = new MutationObserver(() => {
        clearTimeout(popupObserver._timer);
        popupObserver._timer = setTimeout(processPopupLayer, 150);
    });

    // The popup is typically appended to #layers or a top-level portal
    const layersRoot = document.getElementById('layers') || document.body;
    popupObserver.observe(layersRoot, {
        childList: true,
        subtree: true,
    });

    // Also rescan when images load (lazy loading)
    document.addEventListener('load', (e) => {
        if (e.target.tagName === 'IMG' && e.target.src.includes('pbs.twimg.com')) {
            const article = closestArticle(e.target);
            if (article) {
                // Reset enhanced flag so new src gets processed
                e.target.removeAttribute('data-eagle-enhanced');
                annotateMedia(e.target, article);
            }
        }
    }, true);

    console.log('[Eagle X Enhancer] Loaded - media elements will be enriched with Eagle metadata');
})();
