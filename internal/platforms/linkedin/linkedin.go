package linkedin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"git.buetow.org/gos/internal/colour"
	"git.buetow.org/gos/internal/config"
	"git.buetow.org/gos/internal/entry"
	"git.buetow.org/gos/internal/platforms/linkedin/oauth2"
	"git.buetow.org/gos/internal/preview"
	"git.buetow.org/gos/internal/prompt"
)

var errUnauthorized = errors.New("unauthorized access, refresh or create token?")

// linkedInTimeout bounds individual LinkedIn API calls. The interactive OAuth2
// login has its own, longer timeout (oauth2.AuthTimeout) applied inside
// oauth2.LinkedInCreds.
const linkedInTimeout = 10 * time.Second

// addCommonHeaders applies required headers and optional LinkedIn versioning.
func addCommonHeaders(req *http.Request, accessToken, liVersion string) {
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-RestLi-Protocol-Version", "2.0.0")
	if liVersion == "" {
		liVersion = "202601" // Default to latest stable version
	}
	req.Header.Set("LinkedIn-Version", liVersion)
}

func Post(ctx context.Context, args config.Args, sizeLimit int, en entry.Entry) error {
	// A dry run must not get to post, which logs in to LinkedIn, prompts and
	// posts.
	if args.DryRun {
		if _, _, err := en.ContentWithLimit(sizeLimit, true); err != nil {
			return err
		}
		colour.Infoln("Not posting", en, "to LinkedIn as dry-run enabled")
		return nil
	}

	err := post(ctx, args, sizeLimit, en)
	if errors.Is(err, errUnauthorized) {
		colour.Infoln(err, "=> trying to refresh LinkedIn access token")
		// Clear memory and disk so LinkedInCreds does not reload the bad token.
		args.Config.LinkedInAccessToken = ""
		args.Config.LinkedInPersonID = ""
		if werr := args.Config.WriteToDisk(args.ConfigPath); werr != nil {
			return errors.Join(err, werr)
		}
		return post(ctx, args, sizeLimit, en)
	}
	return err
}

func post(ctx context.Context, args config.Args, sizeLimit int, en entry.Entry) error {
	// Pass the parent ctx: LinkedInCreds picks the right timeout itself. A
	// stored token can be non-empty yet expired, so deciding the timeout here
	// based on the token being empty ran the browser login under the short
	// API timeout and always failed with "context deadline exceeded".
	personID, accessToken, err := oauth2.LinkedInCreds(ctx, args)
	if err != nil {
		return err
	}
	content, _, err := en.ContentWithLimit(sizeLimit, false)
	if err != nil {
		return err
	}

	question := "Do you want to post this message to Linkedin?"
	if content, err = prompt.FileAction(question, content, en.Path, prompt.RandomOption); err != nil {
		return err
	}

	// After FileAction so edits during the confirm loop are included.
	if err := prompt.MaybeOpenURLs(args.OAuth2Browser, content); err != nil {
		return err
	}

	// Re-read URLs from the (possibly edited) file for the link preview card.
	_, urls, err := en.Content()
	if err != nil {
		return err
	}

	newCtx, cancel := context.WithTimeout(ctx, linkedInTimeout)
	defer cancel()
	prev, err := preview.New(newCtx, args, urls)
	if err != nil {
		return err
	}

	newCtx, cancel = context.WithTimeout(ctx, linkedInTimeout)
	defer cancel()
	return postMessageToLinkedInAPI(newCtx, personID, accessToken, content, prev, args.Config.LinkedInVersion)
}

// https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api
func postMessageToLinkedInAPI(ctx context.Context, personID, accessToken, content string, prev preview.Preview, liVersion string) error {
	const linkedInPostsURL = "https://api.linkedin.com/rest/posts"

	personURN := fmt.Sprintf("urn:li:person:%s", personID)
	post := map[string]interface{}{
		"author":     personURN,
		"commentary": escapeLinkedInText(content),
		"visibility": "PUBLIC",
		"distribution": map[string]interface{}{
			"feedDistribution":               "MAIN_FEED",
			"targetEntities":                 []string{},
			"thirdPartyDistributionChannels": []string{},
		},
		"lifecycleState":            "PUBLISHED",
		"isReshareDisabledByAuthor": false,
	}

	article := map[string]interface{}{}
	if thumbnailPath, ok := prev.Thumbnail(); ok {
		thumbnailURN, err := postImageToLinkedInAPI(ctx, personURN, accessToken, thumbnailPath, liVersion)
		if err != nil {
			return err
		}
		article["thumbnail"] = thumbnailURN
	}
	if title, url, ok := prev.TitleAndURL(); ok {
		article["title"] = title
		article["source"] = url
		post["content"] = map[string]interface{}{"article": article}
	}

	payload, err := json.Marshal(post)
	if err != nil {
		return fmt.Errorf("error encoding JSON: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", linkedInPostsURL, bytes.NewBuffer(payload))
	if err != nil {
		return fmt.Errorf("error creating request: %w", err)
	}

	// Use configured LinkedIn version if available
	addCommonHeaders(req, accessToken, liVersion)
	if liVersion != "" {
		colour.Infoln("Using LinkedIn-Version", liVersion)
	}

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("error sending request: %w", err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			// Log the error but don't fail the operation since we've already read the data
			colour.Errorln("Error closing response body:", err)
		}
	}()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if resp.StatusCode != http.StatusCreated {
		err = fmt.Errorf("failed to post to LinkedIn. Status: %s: %s", resp.Status, string(body))
		err = annotateStatusError(err, resp.StatusCode, body)
	}
	return err
}

// annotateStatusError adds context to a failed LinkedIn API call: a 401 is
// joined with errUnauthorized so Post can refresh the token and retry, and a
// 426 gets a hint, as it often means the LinkedIn-Version header is no longer
// active.
func annotateStatusError(err error, statusCode int, body []byte) error {
	switch statusCode {
	case http.StatusUnauthorized:
		return errors.Join(err, errUnauthorized)
	case http.StatusUpgradeRequired:
		return fmt.Errorf("%w; LinkedIn API version likely inactive. Set an active 'LinkedInVersion' in config (e.g. 202601) or remove to use default. Response: %s", err, string(body))
	}
	return err
}

// https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/images-api
func postImageToLinkedInAPI(ctx context.Context, personURN, accessToken, imagePath string, liVersion string) (string, error) {
	uploadURL, imageURN, err := initializeImageUpload(ctx, personURN, accessToken, liVersion)
	if err != nil {
		return imageURN, err
	}
	return imageURN, performImageUpload(ctx, imagePath, uploadURL, accessToken)
}

func initializeImageUpload(ctx context.Context, personURN, accessToken string, liVersion string) (string, string, error) {
	const linkedInAPIURL = "https://api.linkedin.com/rest/images?action=initializeUpload"

	type InitializeUploadRequest struct {
		Owner string `json:"owner"`
	}
	requestBody, err := json.Marshal(map[string]interface{}{
		"initializeUploadRequest": InitializeUploadRequest{Owner: personURN},
	})
	if err != nil {
		return "", "", fmt.Errorf("error creating request body: %w", err)
	}

	// Initialize image upload
	req, err := http.NewRequestWithContext(ctx, "POST", linkedInAPIURL, bytes.NewBuffer(requestBody))
	if err != nil {
		return "", "", fmt.Errorf("error creating request: %w", err)
	}

	// Version header is optional and configurable
	addCommonHeaders(req, accessToken, liVersion)

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("error sending request: %w", err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			// Log the error but don't fail the operation since we've already read the data
			colour.Errorln("Error closing response body:", err)
		}
	}()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", "", fmt.Errorf("error reading response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("image upload initialization failed. Status: %s: %s", resp.Status, string(body))
		err = annotateStatusError(err, resp.StatusCode, body)
		return "", "", err
	}

	type InitializeUploadResponse struct {
		Value struct {
			UploadURL string `json:"uploadUrl"`
			Image     string `json:"image"`
		} `json:"value"`
	}
	var response InitializeUploadResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return "", "", fmt.Errorf("error decoding response: %w", err)
	}

	return response.Value.UploadURL, response.Value.Image, nil
}

func performImageUpload(ctx context.Context, imagePath, uploadURL, accessToken string) error {
	file, err := os.Open(imagePath)
	if err != nil {
		return err
	}
	defer func() {
		if err := file.Close(); err != nil {
			// Log the error but don't fail the operation since we've already read the data
			colour.Errorln("Error closing image file:", err)
		}
	}()

	imageData, err := io.ReadAll(file)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, "PUT", uploadURL, bytes.NewBuffer(imageData))
	if err != nil {
		return fmt.Errorf("error creating upload request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/octet-stream")

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("error sending upload request: %w", err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			// Log the error but don't fail the operation since we've already read the data
			colour.Errorln("Error closing response body:", err)
		}
	}()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	fmt.Println(string(body))

	if resp.StatusCode != http.StatusCreated {
		err := fmt.Errorf("upload failed with status %s: %s", resp.Status, string(body))
		if resp.StatusCode == http.StatusUnauthorized {
			err = errors.Join(err, errUnauthorized)
		}
		return err
	}
	return nil
}
