ALTER TABLE endpoints
    ADD COLUMN type_publication_id uuid REFERENCES publications(id),
    ADD COLUMN attributes jsonb,
    ADD CONSTRAINT endpoint_attributes_check CHECK (
        attributes IS NULL OR (type_publication_id IS NOT NULL AND jsonb_typeof(attributes) = 'object')
    );
