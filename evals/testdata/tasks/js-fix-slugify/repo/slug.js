// slugify turns a title into a URL-friendly slug.
function slugify(text) {
  return text.trim().replace(/\s+/g, '-');
}

module.exports = { slugify };
