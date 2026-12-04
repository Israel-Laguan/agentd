FROM node:22-alpine

WORKDIR /app
COPY .next ./.next
COPY package*.json ./
# OFL condition 2: the licence texts travel with the self-hosted fonts (B-102).
COPY app/fonts/*-OFL.txt ./licenses/
RUN npm install --production --legacy-peer-deps

EXPOSE 3000
USER node

EXPOSE 3000
CMD ["npm", "start"]