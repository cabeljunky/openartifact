-- Homebrew bottles on the generic package tables (mapping spec in
-- pkg_homebrew.go). One bottle is one package_files row; the bottles of one
-- version of a formula share its package_versions row.

-- name: GetHomebrewBottle :one
SELECT f.id, f.repository_id, p.name, v.version, v.metadata, f.path, f.filename, f.arch,
       b.blob_key, b.sha256 AS digest, b.size_bytes, f.created_at, f.updated_at
FROM package_files f
JOIN package_versions v ON v.id = f.version_id
JOIN packages p ON p.id = v.package_id
JOIN blobs b ON b.id = f.blob_id
WHERE f.repository_id = sqlc.arg(repository_id) AND f.path = sqlc.arg(path) AND f.deleted_at IS NULL AND p.format = 'homebrew';
