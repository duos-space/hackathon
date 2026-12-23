-- +goose Up
-- night_kopecks остается ценой за номер на двух взрослых и ребенка.
ALTER TABLE routes ADD COLUMN extra_adult_night_kopecks INT UNSIGNED NOT NULL DEFAULT 0;

UPDATE routes SET revision = revision + 1,
    extra_adult_night_kopecks = CASE id
        WHEN 'rail-north' THEN 60000
        WHEN 'rail-south' THEN 40000
        WHEN 'rail-east' THEN 80000
    END
WHERE id IN ('rail-north', 'rail-south', 'rail-east');

-- +goose Down
UPDATE routes SET revision = revision + 1;
ALTER TABLE routes DROP COLUMN extra_adult_night_kopecks;
