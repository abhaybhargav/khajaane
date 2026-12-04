CREATE SCHEMA demo;
CREATE TABLE demo.catalog (sku text PRIMARY KEY, title text NOT NULL);
CREATE TABLE demo.inventory (sku text PRIMARY KEY REFERENCES demo.catalog, on_hand integer NOT NULL);
INSERT INTO demo.catalog VALUES ('A-100', 'Field Notebook'), ('B-200', 'Mechanical Pencil');
INSERT INTO demo.inventory VALUES ('A-100', 27), ('B-200', 13);

CREATE ROLE catalog_reader NOLOGIN;
CREATE ROLE inventory_reader NOLOGIN;
GRANT USAGE ON SCHEMA demo TO catalog_reader, inventory_reader;
GRANT SELECT ON demo.catalog TO catalog_reader;
GRANT SELECT ON demo.inventory TO inventory_reader;
