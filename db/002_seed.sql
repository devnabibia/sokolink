INSERT INTO crops(name, shelf_life_hours, ref_price_kes) VALUES
  ('Tomatoes', 96, 70), ('Kale', 48, 40), ('Mangoes', 144, 90),
  ('Bananas', 120, 50), ('Avocados', 120, 100), ('Cabbage', 240, 35);

INSERT INTO warehouses(name, lat, lng, capacity_kg, cold) VALUES
  ('Kisumu Cold Hub',        -0.1022, 34.7617, 20000, true),
  ('Nakuru Cold Room',       -0.3031, 36.0800, 15000, true),
  ('Eldoret Produce Store',   0.5143, 35.2698, 50000, false);

INSERT INTO transporters(name, phone, vehicle, capacity_kg, lat, lng) VALUES
  ('Otieno Pickup',     '+254711000001', 'Pickup',       1500, -0.0917, 34.7680),
  ('Kakamega Haulers',  '+254711000002', 'Lorry',        5000,  0.2827, 34.7519),
  ('Rift Chill Freight','+254711000003', 'Refrigerated', 3000,  0.5143, 35.2698),
  ('Nakuru Canter',     '+254711000004', 'Canter',       2500, -0.3031, 36.0800);

INSERT INTO buyers(name, phone, lat, lng) VALUES
  ('Kibuye Market Traders',  '+254722000001', -0.1128, 34.7503),
  ('Eldoret Fresh Mart',     '+254722000002',  0.5204, 35.2697),
  ('Wakulima Market Nairobi','+254722000003', -1.2833, 36.8219);

INSERT INTO farmers(name, phone, lat, lng) VALUES
  ('Achieng Odhiambo', '+254700000001', -0.0917, 34.7680),
  ('Wanjala Barasa',   '+254700000002',  0.2827, 34.7519),
  ('Chebet Kiprop',    '+254700000003',  0.5143, 35.2698);

INSERT INTO lots(farmer_id, crop, quantity_kg, remaining_kg, grade, lat, lng, harvested_at, expires_at)
SELECT f.id, v.crop, v.qty::float8, v.qty::float8, v.grade, f.lat, f.lng,
       now() - v.age::float8 * interval '1 hour',
       now() - v.age::float8 * interval '1 hour' + c.shelf_life_hours * interval '1 hour'
FROM (VALUES
  ('+254700000001', 'Tomatoes', 800,  'A', 60),
  ('+254700000001', 'Kale',     300,  'B', 30),
  ('+254700000002', 'Bananas',  1200, 'B', 20),
  ('+254700000003', 'Avocados', 600,  'A', 10)
) AS v(phone, crop, qty, grade, age)
JOIN farmers f ON f.phone = v.phone
JOIN crops c ON c.name = v.crop;

INSERT INTO orders(buyer_id, crop, quantity_kg, remaining_kg, max_price_per_kg, min_grade, lat, lng, needed_by)
SELECT b.id, v.crop, v.qty::float8, v.qty::float8, v.maxp::float8, v.grade, b.lat, b.lng,
       now() + v.hrs::float8 * interval '1 hour'
FROM (VALUES
  ('+254722000001', 'Tomatoes', 500, 90,  'B', 36),
  ('+254722000001', 'Kale',     250, 60,  'B', 24),
  ('+254722000002', 'Bananas',  900, 65,  'C', 48),
  ('+254722000003', 'Avocados', 400, 130, 'A', 48)
) AS v(phone, crop, qty, maxp, grade, hrs)
JOIN buyers b ON b.phone = v.phone;
