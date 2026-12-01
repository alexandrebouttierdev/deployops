-- Exécuté une seule fois, à l'initialisation du volume PostgreSQL de développement.
-- Base dédiée aux tests d'intégration : son schéma est détruit et recréé à
-- chaque exécution des tests.
CREATE DATABASE deployops_test;
