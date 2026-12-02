# T-084: Wiki POC and Documentation

| Field | Value |
| --- | --- |
| Type | task |
| Status | backlog |
| Priority | P3 |
| Sprint | none |
| Parent | none |
| Estimate | S (1-2 hours) |
| Links | `https://github.com/Israel-Laguan/agentd/wiki` |

## Goal

Verify that the GitHub wiki can be used for project documentation and provide clear instructions for team members on how to access and manage wiki content using both the GitHub web interface and command-line tools.

## Background

A proof-of-concept (POC) was conducted on 2026-12-02 to verify wiki operations:
- ✅ Added a welcome page (`Home.md`)
- ✅ Added an architecture overview page (`Architecture.md`)
- ✅ Created and deleted a test page (`demo.md`)

All operations were successful, confirming the wiki is functional and ready for use.

## Done when

- [ ] This ticket documents the POC results and wiki workflow
- [ ] Documentation is added for accessing/managing wiki via `gh` CLI
- [ ] Documentation is added for accessing/managing wiki via GitHub API
- [ ] Team members can independently add/edit/remove wiki pages

## Wiki Access Methods

### Method 1: Web Interface (Simplest)

1. Navigate to: https://github.com/Israel-Laguan/agentd/wiki
2. Click "New Page" or edit existing pages directly
3. Use Markdown syntax for formatting
4. Save changes - GitHub handles version control automatically

### Method 2: Git CLI (For bulk operations)

The wiki is a separate Git repository at `Israel-Laguan/agentd.wiki.git`:

```bash
# Clone the wiki repo
cd /tmp
git clone git@github.com:Israel-Laguan/agentd.wiki.git
cd agentd.wiki

# Create or edit pages (each .md file = one wiki page)
echo "# My New Page" > MyPage.md

# Commit and push
git add MyPage.md
git commit -m "Add new page"
git push origin master
```

**Important notes:**
- Wiki pages are Markdown files (`.md` extension)
- File name = page title (e.g., `Architecture.md` → wiki page named "Architecture")
- The `Home.md` file is the wiki landing page
- All edits are tracked in Git history

### Method 3: GitHub CLI (`gh`)

While `gh` doesn't have direct wiki commands, you can use it to work with the wiki repo:

```bash
# Clone the wiki repository
gh repo clone Israel-Laguan/agentd.wiki
cd agentd.wiki

# Make changes, then push
git add .
git commit -m "Update wiki"
git push
```

### Method 4: GitHub REST API

For programmatic access to wiki pages:

**Prerequisites:**
```bash
# Get your GitHub token (requires repo scope)
GH_TOKEN=$(gh auth status --show-token)
```

**List all wiki pages:**
```bash
curl -s "https://api.github.com/repos/Israel-Laguan/agentd/wiki/pages" \
  -H "Authorization: token $GH_TOKEN" \
  -H "Accept: application/vnd.github.v3+json"
```

**Get a specific page:**
```bash
curl -s "https://api.github.com/repos/Israel-Laguan/agentd/wiki/pages/Home" \
  -H "Authorization: token $GH_TOKEN" \
  -H "Accept: application/vnd.github.v3+json"
```

**Create or update a page:**
```bash
curl -X PUT "https://api.github.com/repos/Israel-Laguan/agentd/wiki/pages/NewPage" \
  -H "Authorization: token $GH_TOKEN" \
  -H "Accept: application/vnd.github.v3+json" \
  -d '{
    "title": "New Page",
    "content": "# New Page Content\n\nThis is my new wiki page.",
    "format": "markdown"
  }'
```

**Delete a page:**
```bash
curl -X DELETE "https://api.github.com/repos/Israel-Laguan/agentd/wiki/pages/PageToDelete" \
  -H "Authorization: token $GH_TOKEN" \
  -H "Accept: application/vnd.github.v3+json"
```

## Current Wiki Structure

As of 2026-12-02, the wiki contains:
```
agentd.wiki/
├── Home.md              # Welcome page with quick links
└── Architecture.md      # System architecture overview
```

## Recommendations

1. **Use web interface** for simple edits and one-off changes
2. **Use Git CLI** for bulk operations, mass updates, or when working offline
3. **Use API** for automation, CI/CD integration, or programmatic management
4. **Keep technical docs in `/docs`** - Wiki is best for user-facing documentation, tutorials, and high-level overviews
5. **Maintain cross-links** - Link between wiki pages and `/docs` where appropriate

## References

- [GitHub Wiki Documentation](https://docs.github.com/en/communities/documenting-your-project-with-wikis)
- [GitHub REST API - Wikis](https://docs.github.com/en/rest/wikis)
- [GitHub CLI Documentation](https://cli.github.com/)

## Notes

- Wiki repositories use a special naming convention: `{owner}/{repo}.wiki.git`
- The first page creation through web UI initializes the wiki Git repository
- Wiki pages support GitHub Flavored Markdown
- All wiki edits are tracked in the wiki's Git history, separate from the main repo
