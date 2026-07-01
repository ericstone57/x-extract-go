// ==UserScript==
// @name         Eagle Enhancer for Instagram
// @namespace    https://github.com/ericstone57
// @version      1.0.6
// @description  Enhance Eagle browser extension media collection from Instagram with first-caption metadata
// @author       ericstone57
// @match        https://www.instagram.com/*
// @grant        none
// @license      MIT
// @run-at       document-idle
// ==/UserScript==

(function () {
    'use strict';

    const INSTAGRAM_ORIGIN = 'https://www.instagram.com';
    const POST_PATH_RE = /^\/(?:[A-Za-z0-9._]+\/)?(p|reel|reels|tv)\/([\w-]+)\/?$/;
    const EAGLE_NAME_MAX_BYTES = 180;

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

    function isVisibleElement(el) {
        const rect = el.getBoundingClientRect();
        return rect.width > 0 && rect.height > 0;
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

    function getVisibleMediaVideos(container) {
        return Array.from(container.querySelectorAll('video'))
            .filter((video) => {
                const rect = video.getBoundingClientRect();
                return rect.width >= 120 && rect.height >= 120;
            });
    }

    function hasVisiblePostMedia(container) {
        return getVisibleMediaImages(container).length > 0 || getVisibleMediaVideos(container).length > 0;
    }

    function getAuthorInfo(container, postUrl) {
        let handle = '';
        const profileLink = Array.from(container.querySelectorAll('a[href]'))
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

    function getAuthorAliases(authorInfo) {
        const aliases = new Set();
        if (authorInfo && authorInfo.handle) {
            aliases.add(authorInfo.handle);
            aliases.add(`@${authorInfo.handle}`);
        }
        if (authorInfo && authorInfo.displayName) aliases.add(authorInfo.displayName);
        return aliases;
    }

    function cleanMetadataText(el) {
        const clone = el.cloneNode(true);
        clone.querySelectorAll('img, svg, button, [role="button"], time, [data-eagle-enhanced]').forEach((node) => node.remove());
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
        return kept.join('\n').replace(/\n{3,}/g, '\n\n').trim();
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
        const lines = (text || '').split('\n').map((line) => line.trim());
        while (lines.length > 0 && (lines[0] === '' || isCommentHeaderLine(lines[0], authorAliases))) lines.shift();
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
        const lines = (text || '').split('\n').map((line) => line.trim());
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

    function getFirstCommentText(container, authorInfo) {
        const heading = Array.from(container.querySelectorAll('h1'))
            .find((el) => isVisibleElement(el) && isUsefulMetadataText(cleanMetadataText(el)));
        if (heading) return stripFirstCommentHeader(cleanMetadataText(heading), authorInfo);

        const listItems = Array.from(container.querySelectorAll('ul li, [role="listitem"]'))
            .filter(isVisibleElement)
            .sort((a, b) => a.getBoundingClientRect().top - b.getBoundingClientRect().top);

        for (const item of listItems) {
            const text = stripFirstCommentHeader(cleanMetadataText(item), authorInfo);
            if (isUsefulMetadataText(text)) return text;
        }

        return extractFirstCaptionFromText(cleanMetadataText(container), authorInfo);
    }

    function getCaptionText(container, authorInfo) {
        const text = getFirstCommentText(container, authorInfo) || stripFirstCommentHeader(cleanMetadataText(container), authorInfo);
        return linkInstagramHashtags(text);
    }

    function getHashtags(text) {
        const tags = new Set();
        const re = /#([\w\u4e00-\u9fff\u3040-\u309f\u30a0-\u30ff]+)/g;
        let match;
        while ((match = re.exec(text || '')) !== null) tags.add(match[1]);
        return [...tags];
    }

    function buildEagleTitle(displayName, handle, postUrl) {
        const parts = [];
        if (displayName) parts.push(displayName);
        if (handle && displayName !== handle && displayName !== `@${handle}`) parts.push(`@${handle}`);
        return toSafeEagleName(parts.join(' '), postUrl);
    }

    function getPostContainer(el) {
        let node = el;
        while (node && node !== document.body) {
            if (hasVisiblePostMedia(node) && (node.querySelector('h1') || node.querySelector('ul li, [role="listitem"]'))) return node;
            node = node.parentElement;
        }
        return document.querySelector('main') || document.body;
    }

    function annotateMedia(mediaEl) {
        if (mediaEl.dataset.eagleEnhanced) return;
        mediaEl.dataset.eagleEnhanced = 'true';

        const container = getPostContainer(mediaEl);
        const postUrl = normalizeInstagramPostUrl(window.location.href) || window.location.href.split('?')[0];
        const { displayName, handle } = getAuthorInfo(container, postUrl);
        const caption = getCaptionText(container, { displayName, handle });

        mediaEl.setAttribute('eagle-title', buildEagleTitle(displayName, handle, postUrl));
        mediaEl.setAttribute('eagle-link', postUrl);

        if (mediaEl.tagName === 'IMG') {
            const src = mediaEl.currentSrc || mediaEl.src || '';
            if (src) mediaEl.setAttribute('eagle-src', src);
        }

        const tags = ['instagram'];
        if (handle) tags.push(handle);
        getHashtags(caption).forEach((tag) => tags.push(tag));
        mediaEl.setAttribute('eagle-tags', tags.join(','));
        mediaEl.setAttribute('eagle-annotation', caption);
    }

    function scanPage() {
        const containers = [
            ...document.querySelectorAll('article'),
            document.querySelector('main'),
            document.body,
        ].filter(Boolean);

        for (const container of containers) {
            for (const img of getVisibleMediaImages(container)) annotateMedia(img);
            for (const video of getVisibleMediaVideos(container)) annotateMedia(video);
        }
    }

    scanPage();

    let timer = null;
    const observer = new MutationObserver(() => {
        clearTimeout(timer);
        timer = setTimeout(scanPage, 300);
    });
    observer.observe(document.body, { childList: true, subtree: true });

    console.log('[Eagle Instagram Enhancer] Loaded - media elements will be enriched with Eagle metadata');
})();
